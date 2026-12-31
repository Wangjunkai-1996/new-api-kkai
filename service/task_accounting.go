package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	KKAIOutboxTopicTaskAccounting = model.KKAIOutboxTopicTaskAccounting
	taskAccountingRetryInterval   = 5 * time.Second
)

type TaskAccountingPayload = model.TaskAccountingPayload

type TaskAccountingHandler struct{}

func (TaskAccountingHandler) Handle(ctx context.Context, event model.KKAIOutboxEvent) error {
	payload := TaskAccountingPayload{}
	if err := common.UnmarshalJsonStr(event.Payload, &payload); err != nil {
		return PermanentKKAIOutboxError(fmt.Errorf("invalid task accounting payload: %w", err))
	}
	if payload.TaskID <= 0 {
		return PermanentKKAIOutboxError(errors.New("invalid task accounting payload: task_id must be positive"))
	}

	mutation, err := model.RecordTaskAccountingStatistics(ctx, payload.TaskID)
	if errors.Is(err, model.ErrTaskAccountingNotReady) {
		if mutation != nil && mutation.Task != nil && mutation.Task.Status == model.TaskStatusUnknown &&
			mutation.Task.PrivateData.MembershipBillingRequestID != "" {
			return DeferKKAIOutboxUntil(time.Now().Add(taskReviewPollInterval), err)
		}
		return DeferKKAIOutboxUntil(time.Now().Add(taskAccountingRetryInterval), err)
	}
	if err != nil {
		return err
	}
	if mutation == nil || mutation.Task == nil || mutation.Skipped ||
		mutation.Task.PrivateData.AccountingState == "" ||
		mutation.Task.PrivateData.AccountingState == model.TaskAccountingStateCompleted {
		return nil
	}

	task := mutation.Task
	accountingContext := task.PrivateData.AccountingContext
	if accountingContext == nil {
		accountingContext = &model.TaskAccountingContext{}
	}
	other := taskBillingOther(task)
	if task.PrivateData.MembershipBillingRequestID != "" {
		appendMembershipPricingLogInfo(other, task.PrivateData.BillingSource, task.PrivateData.MembershipPricing, task.PrivateData.MembershipAssessedQuota, int64(task.PrivateData.AccountingQuota))
	}
	other.SetPublic("is_task", true)
	if accountingContext.RequestPath != "" {
		other.SetPublic("request_path", accountingContext.RequestPath)
	}
	if accountingContext.HasUserGroupRatio {
		other.SetPublic("user_group_ratio", accountingContext.UserGroupRatio)
	}
	attachQuotaSaturationToOther(other, accountingContext.QuotaClamp)

	logMessages := []*common.Message{common.NewMessage("Action {{action}}", map[string]any{"action": task.Action})}
	billingContext := task.PrivateData.BillingContext
	if billingContext != nil && billingContext.PerCallBilling {
		if billingContext.OtherRatios["seconds"] > 0 {
			logMessages = append(logMessages, common.NewMessage("Billed per second"))
		} else {
			logMessages = append(logMessages, common.NewMessage("Billed per request"))
		}
	} else if billingContext != nil {
		var contents []string
		if priceData := taskBillingContextPriceData(billingContext); priceData != nil {
			for key, ratio := range priceData.OtherRatios() {
				if ratio != 1 {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ratio))
				}
			}
		}
		if snapshot := billingContext.TieredSnapshot; snapshot != nil {
			for key, value := range snapshot.UsageFacts {
				contents = append(contents, fmt.Sprintf("%s: %v", key, value))
			}
		}
		sort.Strings(contents)
		if len(contents) > 0 {
			logMessages = append(logMessages, common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": strings.Join(contents, ", ")}))
		}
	}
	other.SetPublic("content_parts", logMessages)
	content := make([]string, 0, len(logMessages))
	for _, message := range logMessages {
		content = append(content, message.Error())
	}

	log := &model.Log{
		Username:  accountingContext.Username,
		TokenName: accountingContext.TokenName,
		ModelName: taskModelName(task),
		Content:   strings.Join(content, ", "),
		Other:     other.JSONString(),
	}
	created, err := model.CompleteTaskAccountingLog(ctx, task.ID, log)
	if err != nil {
		return err
	}
	if created && common.DataExportEnabled {
		nodeName := task.PrivateData.NodeName
		if nodeName == "" {
			nodeName = common.NodeName
		}
		model.LogQuotaData(model.QuotaDataLogParams{
			UserID:    task.UserId,
			Username:  accountingContext.Username,
			ModelName: taskModelName(task),
			Quota:     task.PrivateData.AccountingQuota,
			CreatedAt: log.CreatedAt,
			UseGroup:  task.Group,
			TokenID:   task.PrivateData.TokenId,
			ChannelID: task.ChannelId,
			NodeName:  nodeName,
		})
	}
	return nil
}

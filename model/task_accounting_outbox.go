package model

import (
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const KKAIOutboxTopicTaskAccounting = "task.accounting.v1"

type TaskAccountingPayload struct {
	TaskID int64 `json:"task_id"`
}

func taskAccountingEventKey(taskID int64) string {
	return "task-accounting:" + strconv.FormatInt(taskID, 10)
}

// Wake the original pending events without changing their claim. An active
// handler may have read the old task. Change its schedule even if claimed
// in this same second so its stale deferral cannot overwrite the wake-up.
func wakeTaskReviewEventsTx(tx *gorm.DB, task *Task) error {
	now := time.Now().Unix()
	keys := []string{TaskBillingRecoveryEventKey(task.ID), taskAccountingEventKey(task.ID)}
	return tx.Model(&KKAIOutboxEvent{}).
		Where("event_key IN ? AND aggregate_id = ? AND status = ? AND (available_at > ? OR locked_at > 0)", keys, task.TaskID, KKAIOutboxStatusPending, now).
		Update("available_at", gorm.Expr("CASE WHEN available_at = ? THEN available_at - 1 ELSE ? END", now, now)).Error
}

func enqueueTaskAccounting(tx *gorm.DB, task *Task) error {
	if tx == nil || task == nil || task.ID <= 0 {
		return ErrTaskBillingInvalidRequest
	}
	payload, err := common.Marshal(TaskAccountingPayload{TaskID: task.ID})
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	event := KKAIOutboxEvent{
		EventKey:    taskAccountingEventKey(task.ID),
		Topic:       KKAIOutboxTopicTaskAccounting,
		AggregateID: task.TaskID,
		Payload:     string(payload),
		Status:      KKAIOutboxStatusPending,
		AvailableAt: now,
		CreatedAt:   now,
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event).Error
}

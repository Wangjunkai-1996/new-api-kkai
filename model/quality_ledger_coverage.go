package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityMissingCharges is a reverse completeness check, never a source of
// payable charges. Older receipts use second precision. A matching charge
// may land on another day (slow request), so only the source scan is bounded.
func QualityMissingCharges(tx *gorm.DB, groupKey string, startMS, endMS int64) (int64, error) {
	if tx == nil || groupKey == "" || startMS <= 0 || endMS <= startMS {
		return 0, ErrQualityInvalid
	}
	start, end := startMS/1000, (endMS-1)/1000+1
	var missing int64
	const maxRows = 10000
	// Scan independent ordinary wallet/subscription receipts first. Include
	// missing timestamps at their observed settlement time only for gap
	// detection. Such a timestamp is never used to authorize a refund.
	var receipts []QualityBillingReceipt
	err := tx.Where("tenant_id=0 AND group_key=? AND observed_at_ms>=? AND observed_at_ms<? AND charged_quota>0", groupKey, startMS, endMS).Limit(maxRows + 1).Find(&receipts).Error
	if err != nil {
		return 0, err
	}
	if len(receipts) > maxRows {
		return 0, ErrQualityCoverage
	}
	receiptKeys := make(map[string]int)
	for _, r := range receipts {
		if r.GroupKey != groupKey {
			continue
		}
		if gpt, err := QualityModelClass(r.Model); err == nil && !gpt {
			continue
		}
		if !r.Atomic || r.SentAtMS <= 0 {
			missing++
			continue
		}
		receiptKeys[r.BusinessKey] = r.UserID
	}
	gaps, err := missingQualityBusinessKeys(tx, groupKey, receiptKeys)
	if err != nil {
		return 0, err
	}
	missing += gaps
	// Existing member ledgers include both membership and wallet fallback.
	// Never inspect model names or group membership from the current catalog.
	if MembershipEnabled() || tx.Migrator().HasTable(&MembershipBillingRecord{}) {
		var rows []MembershipBillingRecord
		stamp := "COALESCE(NULLIF(dispatched_at,0),settled_at)"
		err := tx.Model(&MembershipBillingRecord{}).Select("request_id", "user_id", "group_key", "snapshot").
			Where("state=? AND charged_quota>0 AND group_key=? AND "+stamp+">=? AND "+stamp+"<?", "settled", groupKey, start, end).
			Where("user_id IN (?)", tx.Unscoped().Model(&User{}).Select("id").Where("tenant_id=0")).Limit(maxRows + 1).Find(&rows).Error
		if err != nil {
			return 0, err
		}
		if len(rows) > maxRows {
			return 0, ErrQualityCoverage
		}
		keys := make(map[string]int)
		for _, r := range rows {
			if r.GroupKey != groupKey {
				continue
			}
			var frozen struct {
				Model string `json:"model_name"`
				Group string `json:"group_key"`
			}
			if common.UnmarshalJsonStr(r.Snapshot, &frozen) != nil || frozen.Group != "" && frozen.Group != groupKey {
				missing++
				continue
			}
			if gpt, err := QualityModelClass(frozen.Model); err != nil || gpt {
				keys["membership:"+r.RequestID] = r.UserID
			}
		}
		n, err := missingQualityBusinessKeys(tx, groupKey, keys)
		if err != nil {
			return 0, err
		}
		missing += n
	}
	if tx.Migrator().HasTable(&Task{}) {
		// Project just the billing fields. Neither prompt nor credentials in
		// task private_data should be loaded into an accounting report.
		field := func(column, key string) string {
			switch tx.Dialector.Name() {
			case "postgres":
				return fmt.Sprintf("(%s::json #>> '{%s}')", column, key)
			case "mysql":
				return fmt.Sprintf("NULLIF(JSON_UNQUOTE(JSON_EXTRACT(%s,'$.%s')),'null')", column, key)
			default:
				return fmt.Sprintf("json_extract(%s,'$.%s')", column, key)
			}
		}
		contextModel := field("private_data", "billing_context.origin_model_name")
		if tx.Dialector.Name() == "postgres" {
			contextModel = field("private_data", "billing_context,origin_model_name")
		}
		selection := "id,user_id," + tx.Statement.Quote("group") + " AS group_key, COALESCE(NULLIF(" + contextModel + ",'')," + field("properties", "origin_model_name") + ") AS model_name," + field("private_data", "membership_billing_request_id") + " AS member_request"
		var tasks []struct {
			ID                                 int64
			UserID                             int
			GroupKey, ModelName, MemberRequest string
		}
		err := tx.Model(&Task{}).Select(selection).Where(map[string]any{"tenant_id": 0, "group": groupKey, "status": TaskStatusSuccess}).
			Where("quota>0 AND submit_time>=? AND submit_time<?", start, end).Limit(maxRows + 1).Scan(&tasks).Error
		if err != nil {
			return 0, err
		}
		if len(tasks) > maxRows {
			return 0, ErrQualityCoverage
		}
		keys := make(map[string]int)
		for _, task := range tasks {
			if task.GroupKey != groupKey || task.MemberRequest != "" {
				continue
			}
			if gpt, err := QualityModelClass(task.ModelName); err != nil || gpt {
				keys[fmt.Sprintf("task:%d", task.ID)] = task.UserID
			}
		}
		n, err := missingQualityBusinessKeys(tx, groupKey, keys)
		if err != nil {
			return 0, err
		}
		missing += n
	}
	// Neither usage nor subscription reservations have a historical group.
	// Require an exact same-database attribution and a separate terminal
	// financial receipt. A diagnostic log alone must never count as spend.
	if !common.LogConsumeEnabled || LOG_DB != DB || !tx.Migrator().HasTable(&Log{}) {
		return missing, nil
	}
	var sources []string
	if tx.Migrator().HasTable(&SubscriptionPreConsumeRecord{}) {
		sources = append(sources, "EXISTS (SELECT 1 FROM subscription_pre_consume_records s WHERE s.user_id=logs.user_id AND s.request_id=logs.request_id AND s.status='settled')")
	}
	if WalletRefundTrackingEnabled() {
		sources = append(sources, "EXISTS (SELECT 1 FROM wallet_refund_usages w WHERE w.user_id=logs.user_id AND w.request_id=logs.request_id AND w.state='settle' AND w.final_quota>0)")
	}
	if len(sources) == 0 {
		return missing, nil
	}
	var logs []Log
	q := tx.Model(&Log{}).Select("user_id", "request_id", "group", "model_name").Where(map[string]any{"tenant_id": 0, "group": groupKey, "type": LogTypeConsume}).
		Where("quota>0 AND created_at>=? AND created_at<? AND request_id<>''", start, end).
		Where("NOT EXISTS (SELECT 1 FROM quality_billing_receipts r WHERE r.tenant_id=0 AND r.user_id=logs.user_id AND r.request_id=logs.request_id AND r.group_key=?)", groupKey)
	if len(sources) == 1 {
		q = q.Where(sources[0])
	} else {
		q = q.Where("(" + sources[0] + " OR " + sources[1] + ")")
	}
	if err := q.Limit(maxRows + 1).Find(&logs).Error; err != nil {
		return 0, err
	}
	if len(logs) > maxRows {
		return 0, ErrQualityCoverage
	}
	keys := make(map[string]int)
	for _, entry := range logs {
		if entry.Group != groupKey {
			continue
		}
		if gpt, err := QualityModelClass(entry.ModelName); err != nil || gpt {
			keys["relay:"+entry.RequestId] = entry.UserId
		}
	}
	n, err := missingQualityBusinessKeys(tx, groupKey, keys)
	return missing + n, err
}

func missingQualityBusinessKeys(tx *gorm.DB, group string, keys map[string]int) (int64, error) {
	pending := make([]string, 0, len(keys))
	for k := range keys {
		pending = append(pending, k)
	}
	for len(pending) > 0 {
		size := min(len(pending), 300)
		var facts []QualityCharge
		if err := tx.Select("business_key", "group_key", "user_id").Where("tenant_id=0 AND group_key=? AND business_key IN ? AND state='settled' AND charged_quota>0 AND sent_at_ms>0 AND gpt=?", group, pending[:size], true).Find(&facts).Error; err != nil {
			return 0, err
		}
		for _, c := range facts {
			if c.GroupKey == group && keys[c.BusinessKey] == c.UserID {
				delete(keys, c.BusinessKey)
			}
		}
		pending = pending[size:]
	}
	return int64(len(keys)), nil
}

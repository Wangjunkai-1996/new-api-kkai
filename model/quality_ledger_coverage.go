package model

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityMissingCharges checks completeness in the reverse direction. Only
// bound the source by time: a slow request can settle on another day.
func QualityMissingCharges(tx *gorm.DB, groupKey string, startMS, endMS int64) (int64, error) {
	if tx == nil || groupKey == "" || startMS <= 0 || endMS <= startMS {
		return 0, ErrQualityInvalid
	}
	start, end := startMS/1000, (endMS-1)/1000+1
	// The derived source projects a stable key, payer, group, frozen model
	// (or membership snapshot) and whether the source proves a dispatch.
	receipts := tx.Model(&QualityBillingReceipt{}).
		Select("business_key,user_id,group_key,model AS evidence, (atomic AND sent_at_ms>0) AS valid").
		Where("tenant_id=0 AND group_key=? AND observed_at_ms>=? AND observed_at_ms<? AND charged_quota>0", groupKey, startMS, endMS)
	missing, err := missingQualitySources(tx, receipts, groupKey, false)
	if err != nil {
		return 0, err
	}

	// Only fixed expressions below are interpolated. Never use a current
	// catalog entry in place of the billed model.
	key := func(prefix, column string) string {
		if tx.Dialector.Name() == "mysql" {
			return "CONCAT('" + prefix + ":'," + column + ")"
		}
		return "'" + prefix + ":' || " + column
	}
	if MembershipEnabled() || tx.Migrator().HasTable(&MembershipBillingRecord{}) {
		stamp := "COALESCE(NULLIF(dispatched_at,0),settled_at)"
		members := tx.Model(&MembershipBillingRecord{}).
			Select(key("membership", "request_id")+" AS business_key,user_id,group_key,snapshot AS evidence,1 AS valid").
			Where("state=? AND charged_quota>0 AND group_key=? AND "+stamp+">=? AND "+stamp+"<?", "settled", groupKey, start, end).
			Where("user_id IN (?)", tx.Unscoped().Model(&User{}).Select("id").Where("tenant_id=0"))
		n, err := missingQualitySources(tx, members, groupKey, true)
		if err != nil {
			return 0, err
		}
		missing += n
	}
	group := tx.Statement.Quote("group")
	if tx.Migrator().HasTable(&Task{}) {
		// Do not materialize task private data in the application.
		field := qualityJSONField(tx)
		contextModel := field("private_data", "billing_context.origin_model_name")
		if tx.Dialector.Name() == "postgres" {
			contextModel = field("private_data", "billing_context,origin_model_name")
		}
		model := "COALESCE(NULLIF(" + contextModel + ",'')," + field("properties", "origin_model_name") + ",'')"
		tasks := tx.Model(&Task{}).Select(key("task", "id")+" AS business_key,user_id,"+group+" AS group_key,"+model+" AS evidence,1 AS valid").
			Where(map[string]any{"tenant_id": 0, "group": groupKey, "status": TaskStatusSuccess}).
			Where("quota>0 AND submit_time>=? AND submit_time<?", start, end).
			Where("COALESCE(" + field("private_data", "membership_billing_request_id") + ",'')=''")
		n, err := missingQualitySources(tx, tasks, groupKey, false)
		if err != nil {
			return 0, err
		}
		missing += n
	}
	// A diagnostic log alone never proves spend. Require a terminal financial
	// record, and do not count an ordinary receipt twice.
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
	logs := tx.Model(&Log{}).Distinct(key("relay", "request_id")+" AS business_key,user_id,"+group+" AS group_key,model_name AS evidence,1 AS valid").
		Where(map[string]any{"tenant_id": 0, "group": groupKey, "type": LogTypeConsume}).
		Where("quota>0 AND created_at>=? AND created_at<? AND request_id<>''", start, end).
		Where("NOT EXISTS (SELECT 1 FROM quality_billing_receipts r WHERE r.tenant_id=0 AND r.user_id=logs.user_id AND r.request_id=logs.request_id AND r.group_key=?)", groupKey).
		Where("(" + strings.Join(sources, " OR ") + ")")
	n, err := missingQualitySources(tx, logs, groupKey, false)
	return missing + n, err
}

// Stream once over the indexed business-key join. No day-sized key map,
// per-row lookups or nested queries while a cursor owns the connection.
func missingQualitySources(tx, source *gorm.DB, group string, membership bool) (int64, error) {
	rows, err := tx.Table("(?) AS src", source).
		Select("src.business_key,src.group_key,src.evidence,src.valid,src.user_id,c.business_key,c.group_key,c.user_id").
		Joins("LEFT JOIN quality_charges c ON c.tenant_id=0 AND c.business_key=src.business_key AND c.state='settled' AND c.charged_quota>0 AND c.sent_at_ms>0 AND c.gpt=?", true).Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var missing int64
	for rows.Next() {
		var key, sourceGroup, model string
		var valid bool
		var payer int64
		var owner sql.NullInt64
		var origin, originGroup sql.NullString
		if err := rows.Scan(&key, &sourceGroup, &model, &valid, &payer, &origin, &originGroup, &owner); err != nil {
			return 0, err
		}
		if sourceGroup != group {
			continue
		}
		if membership {
			var frozen struct {
				Model string `json:"model_name"`
				Group string `json:"group_key"`
			}
			if common.UnmarshalJsonStr(model, &frozen) != nil || frozen.Group != "" && frozen.Group != group {
				missing++
				continue
			}
			model = frozen.Model
		}
		if gpt, err := QualityModelClass(model); err == nil && !gpt {
			continue
		}
		// Recheck strings for case-insensitive database collations.
		if !valid || !owner.Valid || owner.Int64 != payer || !origin.Valid || origin.String != key || originGroup.String != group {
			missing++
		}
	}
	return missing, rows.Err()
}

// Only callers with fixed column names and JSON paths may use this projection.
func qualityJSONField(tx *gorm.DB) func(string, string) string {
	return func(column, path string) string {
		switch tx.Dialector.Name() {
		case "postgres":
			return fmt.Sprintf("(%s::json #>> '{%s}')", column, path)
		case "mysql":
			return fmt.Sprintf("NULLIF(JSON_UNQUOTE(JSON_EXTRACT(%s,'$.%s')),'null')", column, path)
		default:
			return fmt.Sprintf("json_extract(%s,'$.%s')", column, path)
		}
	}
}

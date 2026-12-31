package model

import (
	"fmt"

	"gorm.io/gorm"
)

// A wallet request started before capture can settle without a refund usage
// receipt. Check the original business records under the beneficiary's user
// lock. Task workers lock the task before the user, so these reads must never
// acquire task-row locks. New reservations serialize on the same user row.
func walletRefundBillingInFlightTx(tx *gorm.DB, userID int) (bool, error) {
	field := "json_extract(private_data, '$.%s')"
	mjKey := "('mj:' || CAST(midjourneys.id AS TEXT))"
	taskKey := "('task:' || tasks.task_id)"
	switch tx.Dialector.Name() {
	case "postgres":
		field = "(private_data::json ->> '%s')"
	case "mysql":
		field = "NULLIF(JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.%s')), 'null')"
		mjKey = "CONCAT('mj:', midjourneys.id)"
		taskKey = "CONCAT('task:', tasks.task_id)"
	}
	source := fmt.Sprintf(field, "billing_source")
	state := fmt.Sprintf(field, "billing_state")
	target := fmt.Sprintf(field, "billing_target_quota")
	memberRequest := fmt.Sprintf(field, "membership_billing_request_id")
	// A financial review cannot invent a provider result. Exempt UNKNOWN
	// only when the original wallet ledger proves the same final decision.
	// In particular, legacy completed tasks with a live hold still block.
	closedTask := tx.Model(&MembershipBillingRecord{}).Select("1").
		Where("user_id = tasks.user_id AND request_id = "+taskKey+" AND request_id = "+memberRequest).
		Where("billing_scope = ? AND source = ? AND charged_quota = tasks.quota", MembershipBillingScopeTask, MembershipWalletSource).
		Where("review_started_at > 0 AND review_resolved_at > 0 AND review_resolution <> '' AND settled_at > 0").
		Where("(state = 'released' AND "+state+" = ?) OR (state = 'settled' AND "+state+" = ?)", TaskBillingStateRefunded, TaskBillingStateCompleted)
	membership := tx.Model(&MembershipBillingRecord{}).Select("1").
		Where("request_id = "+mjKey+" AND user_id = midjourneys.user_id AND billing_scope = ?", MembershipBillingScopeMidjourney)
	usage := tx.Model(&WalletRefundUsage{}).Where("state = ? OR unfunded_quota > 0", "reserved")
	v2, err := qualityV2Tx(tx)
	if err != nil {
		return false, err
	}
	if !v2 {
		paid := tx.Model(&QualityCredit{}).Select("1").Joins("JOIN quality_charges c ON c.charge_id=quality_credits.charge_id").
			Where("c.tenant_id=0 AND c.user_id=wallet_refund_usages.user_id AND c.wallet_usage_id=wallet_refund_usages.request_id AND quality_credits.allocation_key=? AND quality_credits.quota=wallet_refund_usages.unfunded_quota", "debt")
		usage = tx.Model(&WalletRefundUsage{}).Where("state = ? OR (unfunded_quota > 0 AND NOT EXISTS (?))", "reserved", paid)
	} else if qualityFundingReady(tx) {
		debts, err := walletUnpaidDebts(tx, []int{userID})
		if err != nil {
			return false, err
		}
		if d := debts[userID]; d.conflict || d.quota != 0 {
			return true, nil
		}
		usage = tx.Model(&WalletRefundUsage{}).Where("state = ?", "reserved")
	}
	for _, query := range []*gorm.DB{
		usage,
		tx.Model(&MembershipBillingRecord{}).Where("source = ? AND state = ?", MembershipWalletSource, "reserved"),
		tx.Model(&KKAIImageGeneration{}).Where("COALESCE(billing_source, '') NOT IN ? AND COALESCE(billing_state, '') NOT IN ?",
			[]string{TaskBillingSourceSubscription, MembershipSource}, []string{ImageGenerationBillingStateSettled, ImageGenerationBillingStateRefunded}),
		tx.Model(&Task{}).Where("tenant_id = 0 AND COALESCE("+source+", '') NOT IN ?", []string{TaskBillingSourceSubscription, MembershipSource}).
			Where("COALESCE(status, '') NOT IN ? OR "+state+" IN ? OR "+target+" IS NOT NULL",
				[]TaskStatus{TaskStatusSuccess, TaskStatusFailure},
				[]string{TaskBillingStatePending, TaskBillingStateReserved, TaskBillingStateDispatching, TaskBillingStateAccepted, TaskBillingStateAmbiguous}).
			Where("NOT (COALESCE(status, '') = ? AND COALESCE("+source+", '') = ? AND "+target+" IS NULL AND EXISTS (?))", TaskStatusUnknown, MembershipWalletSource, closedTask),
		tx.Model(&Midjourney{}).Where("quota > 0 AND COALESCE(progress, '') <> ? AND NOT EXISTS (?)", "100%", membership),
	} {
		var found int
		result := query.Where("user_id = ?", userID).Select("1").Limit(1).Scan(&found)
		if result.Error != nil || found != 0 {
			return found != 0, result.Error
		}
	}
	return false, nil
}

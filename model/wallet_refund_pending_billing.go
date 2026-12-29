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
	switch tx.Dialector.Name() {
	case "postgres":
		field = "(private_data::json ->> '%s')"
	case "mysql":
		field = "NULLIF(JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.%s')), 'null')"
		mjKey = "CONCAT('mj:', midjourneys.id)"
	}
	source := fmt.Sprintf(field, "billing_source")
	state := fmt.Sprintf(field, "billing_state")
	target := fmt.Sprintf(field, "billing_target_quota")
	membership := tx.Model(&MembershipBillingRecord{}).Select("1").
		Where("request_id = "+mjKey+" AND user_id = midjourneys.user_id AND billing_scope = ?", MembershipBillingScopeMidjourney)
	usage := tx.Model(&WalletRefundUsage{}).Where("state = ? OR unfunded_quota > 0", "reserved")
	if qualityFundingReady(tx) {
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
				[]string{TaskBillingStatePending, TaskBillingStateReserved, TaskBillingStateDispatching, TaskBillingStateAccepted, TaskBillingStateAmbiguous}),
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

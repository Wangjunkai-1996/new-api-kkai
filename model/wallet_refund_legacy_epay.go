package model

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

// The approved historical policy applies to fixed, main-site Epay orders in the
// post-conversion USD-credit era, before general wallet tracking was enabled.
const legacyEpayCutover = 1795833816 // 2026-11-28, production wallet enrollment activation (Unix seconds).
const legacyEpayQuotaPerUnit int64 = 500000
const legacyEpayOpening = "legacy_epay_cny_fifo_v1"

func legacyEpayOrderEligible(order TopUp, receipt WalletPaymentReceipt, epoch *common.CreditEpochCutover) bool {
	if order.WalletLifecycleVersion != 1 || epoch.IsLegacy("top_ups", int64(order.Id)) ||
		order.CreateTime <= 0 || order.CompleteTime < order.CreateTime || order.CompleteTime >= legacyEpayCutover ||
		order.PaymentProvider != PaymentProviderEpay || order.PricingMode != "fixed" || order.TenantID != 0 ||
		order.Currency != "CNY" || order.CurrencyExponent != 2 || order.CreditDisplayUnit != "USD" ||
		order.Amount <= 0 || order.Amount > math.MaxInt64/legacyEpayQuotaPerUnit ||
		order.CreditedQuota != order.Amount*legacyEpayQuotaPerUnit || order.PaidMinor <= 0 ||
		order.PaidMinor > order.Amount*100 || receipt.TopUpID == nil || *receipt.TopUpID != order.Id ||
		receipt.AmountMinor != order.PaidMinor || receipt.Currency != order.Currency || receipt.CurrencyExponent != 2 ||
		receipt.PaidAt < order.CreateTime || receipt.PaidAt > order.CompleteTime ||
		receipt.ReceiptKey != WalletPaymentReceiptKey(order.PaymentProvider, order.ProviderAccountRef, order.ProviderEnvironment, receipt.TransactionID) {
		return false
	}
	var snap struct {
		UserID        int                     `json:"user_id"`
		TenantID      *int64                  `json:"tenant_id"`
		Input         dto.WalletQuoteRequest  `json:"input"`
		CreditedQuota int64                   `json:"credited_quota"`
		StoredAmount  int64                   `json:"stored_amount"`
		ExpectedMinor int64                   `json:"expected_minor"`
		CreditDisplay dto.WalletCreditDisplay `json:"credit_display"`
		PricingMode   string                  `json:"pricing_mode"`
		Currency      string                  `json:"currency"`
		Exponent      int                     `json:"exponent"`
		AccountRef    string                  `json:"account_ref"`
		Environment   string                  `json:"environment"`
		RefundTerms   *dto.WalletRefundTerms  `json:"refund_terms"`
	}
	if common.UnmarshalJsonStr(order.PricingSnapshot, &snap) != nil {
		return false
	}
	amount := strconv.FormatInt(order.Amount, 10)
	return snap.RefundTerms == nil && snap.TenantID != nil && *snap.TenantID == 0 && snap.UserID == order.UserId &&
		snap.Input.PaymentProvider == order.PaymentProvider && snap.Input.PaymentMethod == order.PaymentMethod && snap.Input.Amount == amount &&
		order.CreditDisplayAmount == amount && snap.CreditDisplay.Amount == amount && snap.CreditDisplay.Unit == order.CreditDisplayUnit &&
		snap.CreditedQuota == order.CreditedQuota && snap.ExpectedMinor == order.PaidMinor && snap.StoredAmount == order.Amount &&
		snap.Currency == order.Currency && snap.Exponent == 2 && snap.PricingMode == order.PricingMode &&
		snap.AccountRef != "" && snap.AccountRef == order.ProviderAccountRef && snap.Environment != "" && snap.Environment == order.ProviderEnvironment
}

// WalletRefundLegacyEpayLotsTx returns a read-only proposal. Only account-level
// totals independently corroborated by a complete set of wallet usage records
// can be allocated using the approved historical FIFO policy.
func WalletRefundLegacyEpayLotsTx(tx *gorm.DB, userID int, locked bool) ([]WalletRefundFundingLot, error) {
	if tx == nil || userID <= 0 {
		return nil, ErrWalletRefundFunding
	}
	if !WalletRefundTrackingEnabled() || LOG_DB != DB {
		return nil, nil
	}
	var u User
	q := tx
	if locked {
		q = lockForUpdate(tx)
	}
	if err := q.Select("id", "quota", "used_quota", "request_count", "aff_history", "aff_quota").Where("id=? AND tenant_id=0", userID).Take(&u).Error; err != nil {
		return nil, err
	}
	if u.Quota < 0 || u.UsedQuota < 0 || u.RequestCount < 0 || u.AffQuota != 0 || u.AffHistoryQuota != 0 {
		return nil, nil
	}
	var orders []TopUp
	orderQuery := WalletTopUpOnlyQuery(tx.Model(&TopUp{})).
		Where("top_ups.user_id=? AND top_ups.tenant_id=0 AND top_ups.status=?", userID, common.TopUpStatusSuccess)
	if err := orderQuery.Select(walletRefundPurchaseColumns + ", amount, complete_time, credit_display_amount, credit_display_unit").
		Order("top_ups.complete_time, top_ups.id").Find(&orders).Error; err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return nil, nil
	}
	epoch, err := common.CurrentCreditEpoch()
	if err != nil {
		return nil, err
	}
	if epoch != nil {
		if _, ok := epoch.LegacyMaxIDs["top_ups"]; !ok {
			return nil, common.ErrCreditEpochInvalid
		}
	}
	receipts, err := walletRefundReviewPayments(tx, userID, orders)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, order := range orders {
		if !legacyEpayOrderEligible(order, receipts[order.Id], epoch) || total > math.MaxInt64-order.CreditedQuota {
			return nil, nil
		}
		total += order.CreditedQuota
	}
	if u.UsedQuota > total || total-u.UsedQuota != u.Quota {
		return nil, nil
	}
	ok, err := WalletRefundTriggerInstalled(tx)
	if err != nil || !ok {
		return nil, err
	}
	pending, err := walletRefundBillingInFlightTx(tx, userID)
	if err != nil || pending {
		return nil, err
	}
	for _, query := range []*gorm.DB{
		tx.Model(&WalletRefundFundingAccount{}).Where("user_id=?", userID),
		tx.Model(&WalletRefundCase{}).Where("user_id=?", userID),
		tx.Model(&WalletRefundRewardHold{}).Where("user_id=? AND held_quota>0 AND state IN ?", userID, []string{"held", "committed"}),
		tx.Unscoped().Model(&Redemption{}).Where("used_user_id=?", userID),
		tx.Model(&Checkin{}).Where("user_id=? AND quota_awarded<>0", userID),
		tx.Model(&KKAIInternalBalanceAdjustment{}).Where("user_id=? AND delta<>0", userID),
	} {
		var exists int
		if err := query.Select("1").Limit(1).Scan(&exists).Error; err != nil {
			return nil, err
		}
		if exists != 0 {
			return nil, nil
		}
	}
	// Adjustment audits belong to the operator. Match the target ID in the
	// structured record, including soft-deleted or subsequently renamed users.
	targetExpr := "json_extract(other, '$.op.params.target_user_id')"
	switch tx.Dialector.Name() {
	case "mysql":
		targetExpr = "JSON_UNQUOTE(" + targetExpr + ")"
	case "postgres":
		targetExpr = "other::jsonb #>> '{op,params,target_user_id}'"
	case "sqlite":
		targetExpr = "CAST(" + targetExpr + " AS TEXT)"
	}
	var adjusted int
	if err := tx.Model(&AuditLog{}).Where("success=? AND action IN ?", true, []string{"user.quota_add", "user.quota_subtract", "user.quota_override"}).
		Where(targetExpr+" = ?", strconv.Itoa(userID)).Select("1").Limit(1).Scan(&adjusted).Error; err != nil {
		return nil, err
	}
	if adjusted != 0 {
		return nil, nil
	}
	var consumed int64
	var count, creditIndex int
	var available int64
	seen := make(map[string]struct{})
	// Stream chronological ledger facts; reject gifts, reversals and non-wallet
	// debits. Error and cancellation telemetry is never treated as money.
	rows, err := tx.Model(&Log{}).Where("user_id=? AND type NOT IN ?", userID, []int{LogTypeError, LogTypeCancelled, LogTypeLogin}).
		Select("type,tenant_id,created_at,request_id,quota,other").Order("created_at,id").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l Log
		if err := tx.ScanRows(rows, &l); err != nil {
			return nil, err
		}
		if l.Type != LogTypeConsume {
			// Top-up/system messages may be descriptive. A separate, unclassified
			// balance event prevents exact reconciliation.
			return nil, nil
		}
		var m struct {
			Source string `json:"billing_source"`
		}
		if l.TenantID != 0 || l.RequestId == "" || l.Quota < 0 || common.UnmarshalJsonStr(l.Other, &m) != nil || m.Source != "wallet" {
			return nil, nil
		}
		if _, ok := seen[l.RequestId]; ok {
			return nil, nil
		}
		seen[l.RequestId] = struct{}{}
		for creditIndex < len(orders) && orders[creditIndex].CompleteTime <= l.CreatedAt {
			available += orders[creditIndex].CreditedQuota
			creditIndex++
		}
		if int64(l.Quota) > available {
			return nil, nil
		}
		available -= int64(l.Quota)
		consumed += int64(l.Quota)
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if consumed != u.UsedQuota || count != u.RequestCount {
		return nil, nil
	}
	lots := make([]WalletRefundFundingLot, 0, len(orders))
	for _, order := range orders {
		used := min(consumed, order.CreditedQuota)
		consumed -= used
		lots = append(lots, WalletRefundFundingLot{
			UserID: userID, TopUpID: order.Id, SourceKey: strconv.Itoa(order.Id), SourceKind: "topup",
			CompletedAt: order.CompleteTime, TotalQuota: order.CreditedQuota,
			AvailableQuota: order.CreditedQuota - used, ConsumedQuota: used,
			PriceNumerator: 1, PriceDenominator: legacyEpayQuotaPerUnit / 100, TermsVersion: WalletRefundTermsVersion,
		})
	}
	return lots, nil
}

// The caller holds the user row and has recomputed and matched this proposal
// to the operator's confirmed quote in the same transaction.
func BookWalletRefundLegacyEpayLotsTx(tx *gorm.DB, userID, actorID int, lots []WalletRefundFundingLot) error {
	if userID <= 0 || actorID <= 0 || len(lots) == 0 {
		return ErrWalletRefundFunding
	}
	payload, err := common.Marshal(struct {
		Policy string                   `json:"policy"`
		Lots   []WalletRefundFundingLot `json:"lots"`
	}{legacyEpayOpening, lots})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(payload)
	if err := tx.Create(&WalletRefundFundingAccount{UserID: userID, Ready: true, Version: 1, OpeningActor: actorID, OpenedAt: common.GetTimestamp(), OpeningEvidence: legacyEpayOpening, OpeningDigest: hex.EncodeToString(digest[:])}).Error; err != nil {
		return err
	}
	if err := tx.CreateInBatches(&lots, 100).Error; err != nil {
		return err
	}
	return tx.Create(&WalletRefundFundingOpeningProof{UserID: userID, Payload: string(payload)}).Error
}

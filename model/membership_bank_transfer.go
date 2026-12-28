package model

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const MembershipBankTransfer = "bank_transfer"

var (
	ErrBankTransferUsed    = errors.New("bank transfer already recorded")
	ErrBankTransferBlocked = errors.New("resolve existing membership orders first")
	bankReferencePattern   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{3,127}$`)
	bankOperationPattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

// Kept in the immutable order terms so payment, entitlement and operator evidence
// commit together even when the operational audit log is on another database.
type MembershipBankRecord struct {
	Payer          string `json:"payer"`
	ActorID        int    `json:"actor_id,omitempty"`
	Operator       string `json:"operator,omitempty"`
	ConfirmedAt    int64  `json:"confirmed_at"`
	PreviousTier   string `json:"previous_tier,omitempty"`
	PreviousExpiry int64  `json:"previous_expiry,omitempty"`
	CarriedQuota   int64  `json:"carried_quota"`
}

type MembershipBankInput struct {
	TierID            string `json:"tier_id"`
	ReleaseID         int64  `json:"release_id"`
	ExpectedAccountID int64  `json:"expected_account_id"`
	ExpectedRevision  int64  `json:"expected_revision"`
	AmountMinor       int64  `json:"amount_minor"`
	Currency          string `json:"currency"`
	ReceiptID         string `json:"receipt_id"`
	Payer             string `json:"payer"`
	OperationID       string `json:"operation_id"`
	Confirmed         bool   `json:"confirmed"`
}

func ConfirmMembershipBankTransfer(actorID, userID int, input MembershipBankInput) (*MembershipOrder, error) {
	input.Payer = strings.TrimSpace(input.Payer)
	input.ReceiptID = strings.ToUpper(strings.TrimSpace(input.ReceiptID))
	if actorID <= 0 || userID <= 0 || !input.Confirmed || input.AmountMinor <= 0 || input.Currency != "CNY" ||
		input.ReleaseID <= 0 || input.TierID == "" || !bankOperationPattern.MatchString(input.OperationID) ||
		!bankReferencePattern.MatchString(input.ReceiptID) || input.Payer == "" || utf8.RuneCountInString(input.Payer) > 128 ||
		strings.IndexFunc(input.Payer, unicode.IsControl) >= 0 {
		return nil, ErrMembershipInvalidInput
	}
	if !MembershipEnabled() {
		return nil, ErrMembershipDisabled
	}
	if err := CheckMembershipSchema(); err != nil {
		return nil, err
	}
	if !MembershipPaymentSchemaAvailable() {
		return nil, ErrMembershipPaymentSchema
	}
	tradeNo := "MBT" + input.OperationID
	var order MembershipOrder
	err := membershipTransaction(func(tx *gorm.DB) error {
		order = MembershipOrder{}
		user, state, err := lockMembershipUserTx(tx, userID)
		if err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled || user.TenantID != PlatformTenantID || user.Role != common.RoleCommonUser {
			return ErrMembershipConflict
		}
		var actor User
		if err := lockForShare(tx).Select("id", "role", "status", "tenant_id").First(&actor, actorID).Error; err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser || actor.Status != common.UserStatusEnabled || actor.TenantID != PlatformTenantID {
			return ErrMembershipInvalidInput
		}

		receiptKey := MembershipBankTransfer + ":" + input.ReceiptID
		var previous MembershipOrder
		err = tx.Where("trade_no = ? OR receipt_key = ?", tradeNo, receiptKey).First(&previous).Error
		if err == nil {
			var terms MembershipOrderTerms
			if previous.TradeNo != tradeNo || previous.ReceiptKey == nil || *previous.ReceiptKey != receiptKey ||
				previous.UserID != userID || previous.Status != MembershipOrderSuccess || previous.AmountMinor != input.AmountMinor ||
				previous.TierID != input.TierID || previous.ReleaseID != input.ReleaseID || previous.Currency != input.Currency ||
				common.UnmarshalJsonStr(previous.Terms, &terms) != nil || terms.BankTransfer == nil || terms.BankTransfer.ActorID != actorID ||
				terms.BankTransfer.Payer != input.Payer || terms.ExpectedAccountID != input.ExpectedAccountID || terms.ExpectedRevision != input.ExpectedRevision {
				return ErrBankTransferUsed
			}
			order = previous
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var count int64
		if err := tx.Model(&WalletPaymentReceipt{}).Where("UPPER(transaction_id) = ?", input.ReceiptID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrBankTransferUsed
		}
		if state.PendingOrderID != 0 {
			return ErrBankTransferBlocked
		}
		if err := checkMembershipBankOrdersTx(tx, userID); err != nil {
			return err
		}

		var current MembershipCatalogState
		if err := lockForShare(tx).First(&current, 1).Error; err != nil {
			return err
		}
		if !current.SalesEnabled {
			return ErrMembershipDisabled
		}
		if current.ReleaseID != input.ReleaseID {
			return ErrMembershipConflict
		}
		catalog, err := membershipCatalogTx(tx, current.ReleaseID)
		if err != nil {
			return err
		}
		var tier MembershipTier
		for _, candidate := range catalog.Tiers {
			if candidate.ID == input.TierID {
				tier = candidate
				break
			}
		}
		if !tier.Enabled || tier.Currency != input.Currency || tier.PriceMinor != input.AmountMinor || tier.Quota <= 0 {
			return ErrMembershipInvalidInput
		}
		now := common.GetTimestamp()
		account, err := membershipAccountTx(tx, userID, now)
		if err != nil {
			return err
		}
		bank := &MembershipBankRecord{Payer: input.Payer, ActorID: actorID, ConfirmedAt: now}
		terms, err := membershipPurchaseTerms(tier, current.ReleaseID, account, now, input.ExpectedAccountID, input.ExpectedRevision)
		if err != nil {
			return err
		}
		if account != nil && account.ActiveAt(now) {
			bank.PreviousTier, bank.PreviousExpiry, bank.CarriedQuota = account.TierID, account.ExpiresAt, account.AmountTotal-account.AmountUsed
		}
		terms.BankTransfer = bank
		payload, err := common.Marshal(terms)
		if err != nil {
			return err
		}
		order = MembershipOrder{TradeNo: tradeNo, UserID: userID, TierID: tier.ID, ReleaseID: current.ReleaseID, AmountMinor: tier.PriceMinor, Currency: tier.Currency,
			Provider: MembershipBankTransfer, PaymentMethod: MembershipBankTransfer, Status: MembershipOrderPending, Terms: string(payload), CreatedAt: now, ExpiresAt: now + MembershipCheckoutSeconds}
		if err := tx.Create(&order).Error; err != nil {
			return err
		}
		payment := MembershipPaymentInput{TradeNo: tradeNo, Provider: MembershipBankTransfer, ReceiptID: input.ReceiptID, AmountMinor: input.AmountMinor, Currency: input.Currency, OneTime: true, Paid: true}
		if err := applyMembershipPaymentTx(tx, &order, state, payment, now, nil, true); err != nil {
			return err
		}
		// Unlike an online notification, a conflicting manual entry must roll back.
		if order.Status != MembershipOrderSuccess {
			if order.ReceiptKey == nil {
				return ErrBankTransferUsed
			}
			return ErrMembershipConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &order, nil
}

func checkMembershipBankOrdersTx(tx *gorm.DB, userID int) error {
	orders := tx.Model(&MembershipOrder{}).Select("id").Where("user_id = ?", userID)
	unresolved := tx.Model(&MembershipOrder{}).Select("id").Where("user_id = ? AND resolved_at = 0", userID)
	queries := []*gorm.DB{
		tx.Model(&MembershipOrder{}).Where("user_id = ? AND (status = ? OR (resolved_at = 0 AND (status = ? OR exception_reason <> '')))", userID, MembershipOrderPending, MembershipOrderException),
		tx.Model(&MembershipPaymentReceipt{}).Where("order_id IN (?) AND status = ?", orders, MembershipOrderException),
		tx.Model(&MembershipPaymentCheck{}).Where("order_id IN (?) AND (status = ? OR (status = ? AND (callback_received_at > 0 OR claim_until > ?)))", unresolved, MembershipPaymentReview, MembershipPaymentPending, common.GetTimestamp()),
		tx.Model(&MembershipPaymentEvidence{}).Where("order_id IN (?) AND status IN ?", unresolved, []string{MembershipPaymentPending, MembershipPaymentReview}),
		tx.Model(&SubscriptionOrder{}).Where("user_id = ? AND status IN ?", userID, []string{common.TopUpStatusPending, MembershipOrderException}),
		tx.Model(&UserSubscription{}).Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", common.GetTimestamp()),
	}
	for _, q := range queries {
		var count int64
		if err := q.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrBankTransferBlocked
		}
	}
	return nil
}

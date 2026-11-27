package model

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	KKAIOutboxTopicTopUpCompleted = "kkai.billing.topup.completed"
	topUpRebateActiveFromIDEnv    = "TOPUP_REBATE_ACTIVE_FROM_ID"
)

var (
	ErrTopUpFinalizationInvalidInput = errors.New("invalid topup finalization input")
	ErrTopUpQuotaInvalid             = errors.New("invalid topup quota delta")
	ErrTopUpPaymentProviderInvalid   = errors.New("invalid topup payment provider")
	ErrTopUpLegacyReviewRequired     = errors.New("legacy topup is on hold; manual review is required")
	errTopUpRebateBoundaryInvalid    = errors.New("invalid topup rebate active boundary")
)

type TopUpUserPatch struct {
	StripeCustomer *string
	EmailIfEmpty   *string
}

type TopUpCompletion struct {
	QuotaDelta    int64
	PaymentMethod string
	UserPatch     TopUpUserPatch
}

type PrepareTopUpCompletion func(*TopUp, *User) (TopUpCompletion, error)

type FinalizeTopUpInput struct {
	TradeNo          string
	ExpectedProvider string
	Prepare          PrepareTopUpCompletion
	CompletedAt      int64
	PaymentReceipt   *TopUpPaymentReceipt
}

type FinalizeTopUpResult struct {
	TopUp            TopUp
	QuotaDelta       int64
	AlreadyCompleted bool
}

type TopUpCompletedEvent struct {
	SchemaVersion   int    `json:"schema_version"`
	EventKey        string `json:"event_key"`
	EventType       string `json:"event_type"`
	SourceOrderID   int64  `json:"source_order_id"`
	InviteeID       int64  `json:"invitee_id"`
	InviterID       *int64 `json:"inviter_id"`
	InviterGroup    string `json:"inviter_group"`
	CreditedQuota   int64  `json:"credited_quota"`
	CompletedAt     int64  `json:"completed_at"`
	PaymentProvider string `json:"payment_provider"`
}

type TopUpCompletedEventInput struct {
	SourceOrderID   int64
	InviteeID       int64
	InviterID       *int64
	InviterGroup    string
	CreditedQuota   int64
	CompletedAt     int64
	PaymentProvider string
}

func NewTopUpCompletedEvent(input TopUpCompletedEventInput) (*TopUpCompletedEvent, error) {
	return newCompletedRebateEvent(input, "topup")
}

func NewRedemptionCompletedEvent(input TopUpCompletedEventInput) (*TopUpCompletedEvent, error) {
	input.PaymentProvider = PaymentProviderRedemption
	return newCompletedRebateEvent(input, "redemption")
}

func newCompletedRebateEvent(input TopUpCompletedEventInput, eventKeyPrefix string) (*TopUpCompletedEvent, error) {
	if input.SourceOrderID <= 0 || input.InviteeID <= 0 || input.CreditedQuota <= 0 ||
		input.CompletedAt <= 0 || strings.TrimSpace(input.PaymentProvider) == "" ||
		(input.InviterID != nil && *input.InviterID <= 0) ||
		(eventKeyPrefix != "topup" && eventKeyPrefix != "redemption") {
		return nil, ErrTopUpFinalizationInvalidInput
	}
	inviterGroup := strings.TrimSpace(input.InviterGroup)
	if inviterGroup == "" {
		inviterGroup = "default"
	}
	return &TopUpCompletedEvent{
		SchemaVersion:   2,
		EventKey:        fmt.Sprintf("newapi:%s:%d", eventKeyPrefix, input.SourceOrderID),
		EventType:       "topup.completed",
		SourceOrderID:   input.SourceOrderID,
		InviteeID:       input.InviteeID,
		InviterID:       input.InviterID,
		InviterGroup:    inviterGroup,
		CreditedQuota:   input.CreditedQuota,
		CompletedAt:     input.CompletedAt,
		PaymentProvider: strings.TrimSpace(input.PaymentProvider),
	}, nil
}

func FinalizeTopUp(input FinalizeTopUpInput) (*FinalizeTopUpResult, error) {
	if strings.TrimSpace(input.TradeNo) == "" || input.Prepare == nil {
		return nil, ErrTopUpFinalizationInvalidInput
	}
	completedAt := input.CompletedAt
	if completedAt <= 0 {
		completedAt = common.GetTimestamp()
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		result, err := finalizeTopUpOnce(input, completedAt)
		if err == nil {
			invalidateTopUpUserCache(result)
			return result, nil
		}
		lastErr = err
		if input.PaymentReceipt == nil {
			completed, lookupErr := completedTopUpReplay(input)
			if lookupErr == nil && completed != nil {
				return completed, nil
			}
		}
		if !isSQLiteBusyError(err) {
			return nil, err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return nil, lastErr
}

func finalizeTopUpOnce(input FinalizeTopUpInput, completedAt int64) (*FinalizeTopUpResult, error) {
	result := &FinalizeTopUpResult{}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		topUp, err := lockTopUpByTradeNo(tx, input.TradeNo)
		if err != nil {
			return err
		}
		if input.ExpectedProvider != "" && topUp.PaymentProvider != input.ExpectedProvider {
			return ErrPaymentMethodMismatch
		}
		result.TopUp = *topUp
		if topUp.Status != common.TopUpStatusPending && topUp.Status != common.TopUpStatusSuccess {
			return ErrTopUpStatusInvalid
		}
		if input.PaymentReceipt != nil {
			if err := recordInvoiceTopUpReceiptTx(tx, *topUp, *input.PaymentReceipt, completedAt); err != nil {
				return err
			}
		}
		if topUp.Status == common.TopUpStatusSuccess {
			result.AlreadyCompleted = true
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}

		completed, err := completeLockedTopUpTx(tx, topUp, input, completedAt)
		if err != nil {
			return err
		}
		*result = *completed
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

// completeLockedTopUpTx is shared by the ordinary pending-only path and the
// independently verified late-payment path. Caller owns the top-up row lock.
func completeLockedTopUpTx(tx *gorm.DB, topUp *TopUp, input FinalizeTopUpInput, completedAt int64) (*FinalizeTopUpResult, error) {
	result := &FinalizeTopUpResult{}

	epoch, err := common.CurrentCreditEpoch()
	if err != nil {
		return nil, err
	}
	if epoch != nil {
		if _, ok := epoch.LegacyMaxIDs["top_ups"]; !ok {
			return nil, common.ErrCreditEpochInvalid
		}
	}
	if epoch.IsLegacy("top_ups", int64(topUp.Id)) {
		return nil, ErrTopUpLegacyReviewRequired
	}
	user := &User{}
	if err := lockForUpdate(tx).Where("id = ?", topUp.UserId).First(user).Error; err != nil {
		return nil, err
	}
	if topUp.TenantID != user.TenantID || (user.TenantID > 0 && (topUp.PaymentProvider != PaymentProviderEpay || topUp.Currency != ResellerCurrencyCNY || topUp.PaidMinor <= 0)) {
		return nil, ErrResellerFinanceInvalidInput
	}
	completion, err := input.Prepare(topUp, user)
	if err != nil {
		return nil, err
	}
	if completion.QuotaDelta <= 0 {
		return nil, ErrTopUpQuotaInvalid
	}
	if completion.PaymentMethod != "" {
		topUp.PaymentMethod = completion.PaymentMethod
	}
	topUp.Status = common.TopUpStatusSuccess
	topUp.CompleteTime = completedAt
	if err := tx.Save(topUp).Error; err != nil {
		return nil, err
	}

	updates := map[string]any{"quota": gorm.Expr("quota + ?", completion.QuotaDelta)}
	if completion.UserPatch.StripeCustomer != nil {
		updates["stripe_customer"] = *completion.UserPatch.StripeCustomer
	}
	if completion.UserPatch.EmailIfEmpty != nil && user.Email == "" {
		updates["email"] = *completion.UserPatch.EmailIfEmpty
	}
	maximumQuotaBeforeCredit := int64(math.MaxInt64) - completion.QuotaDelta
	if user.Quota > maximumQuotaBeforeCredit {
		return nil, ErrTopUpQuotaInvalid
	}
	updated := userQuotaCreditQuery(tx, user.Id, completion.QuotaDelta).Updates(updates)
	if updated.Error != nil {
		return nil, updated.Error
	}
	if updated.RowsAffected != 1 {
		return nil, ErrTopUpQuotaInvalid
	}

	if err := walletRefundRecordTopUpTx(tx, topUp, completion.QuotaDelta, user.Quota); err != nil {
		return nil, err
	}

	if topUp.TenantID > 0 {
		fee, err := decimalCeilInt64(decimal.NewFromInt(topUp.PaidMinor).Mul(decimal.RequireFromString(ResellerPaymentFeeRate)))
		if err != nil {
			return nil, err
		}
		_, err = CreateCustomerPaymentLotTx(tx, ResellerPaymentLotInput{
			TenantID: topUp.TenantID, CustomerID: user.Id, TopUpID: int64(topUp.Id),
			OperationID: fmt.Sprintf("topup:%d", topUp.Id), PaidMinor: topUp.PaidMinor,
			PaymentFeeMinor: fee, CreditedQuota: completion.QuotaDelta, Now: completedAt,
		})
		if err != nil {
			return nil, err
		}
	} else {
		activeFromID, err := topUpRebateActiveFromID()
		if err != nil {
			return nil, err
		}
		if int64(topUp.Id) >= activeFromID {
			if err := enqueueTopUpCompletedEvent(tx, topUp, user, completion.QuotaDelta, completedAt); err != nil {
				return nil, err
			}
		}
	}

	result.TopUp = *topUp
	result.QuotaDelta = completion.QuotaDelta
	return result, nil
}

func topUpRebateActiveFromID() (int64, error) {
	raw := strings.TrimSpace(os.Getenv(topUpRebateActiveFromIDEnv))
	if raw == "" {
		return 1, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, errTopUpRebateBoundaryInvalid
	}
	return value, nil
}

func enqueueTopUpCompletedEvent(tx *gorm.DB, topUp *TopUp, invitee *User, creditedQuota int64, completedAt int64) error {
	payload, err := buildTopUpCompletedEvent(tx, topUp, invitee, creditedQuota, completedAt)
	if err != nil {
		return err
	}
	return enqueueCompletedRebateEvent(tx, payload, fmt.Sprintf("%d", topUp.Id), completedAt)
}

func enqueueRedemptionCompletedEvent(tx *gorm.DB, redemption *Redemption, invitee *User, completedAt int64) error {
	payload, err := buildRedemptionCompletedEvent(tx, redemption, invitee, completedAt)
	if err != nil {
		return err
	}
	return enqueueCompletedRebateEvent(tx, payload, fmt.Sprintf("%d", redemption.Id), completedAt)
}

func enqueueCompletedRebateEvent(tx *gorm.DB, payload *TopUpCompletedEvent, aggregateID string, completedAt int64) error {
	payloadJSON, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Create(&KKAIOutboxEvent{
		EventKey:    payload.EventKey,
		Topic:       KKAIOutboxTopicTopUpCompleted,
		AggregateID: aggregateID,
		Payload:     string(payloadJSON),
		Status:      KKAIOutboxStatusPending,
		AvailableAt: completedAt,
		CreatedAt:   completedAt,
	}).Error
}

func completedTopUpReplay(input FinalizeTopUpInput) (*FinalizeTopUpResult, error) {
	topUp, err := FindTopUpByTradeNo(input.TradeNo)
	if err != nil {
		return nil, err
	}
	if input.ExpectedProvider != "" && topUp.PaymentProvider != input.ExpectedProvider {
		return nil, ErrPaymentMethodMismatch
	}
	if topUp.Status != common.TopUpStatusSuccess {
		return nil, ErrTopUpStatusInvalid
	}
	return &FinalizeTopUpResult{TopUp: *topUp, AlreadyCompleted: true}, nil
}

func invalidateTopUpUserCache(result *FinalizeTopUpResult) {
	if result == nil || result.AlreadyCompleted {
		return
	}
	if err := InvalidateUserCache(result.TopUp.UserId); err != nil {
		common.SysLog("failed to invalidate user cache after topup finalization")
	}
}

func isSQLiteBusyError(err error) bool {
	if err == nil || !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "sqlite_busy") || strings.Contains(message, "database is locked")
}

func lockTopUpByTradeNo(tx *gorm.DB, tradeNo string) (*TopUp, error) {
	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}
	topUp := &TopUp{}
	if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	return topUp, nil
}

func buildTopUpCompletedEvent(tx *gorm.DB, topUp *TopUp, invitee *User, creditedQuota int64, completedAt int64) (*TopUpCompletedEvent, error) {
	inviterID, inviterGroup, err := rebateInviterIdentity(tx, invitee, fmt.Sprintf("topup_id=%d", topUp.Id))
	if err != nil {
		return nil, err
	}
	return NewTopUpCompletedEvent(TopUpCompletedEventInput{
		SourceOrderID:   int64(topUp.Id),
		InviteeID:       int64(topUp.UserId),
		InviterID:       inviterID,
		InviterGroup:    inviterGroup,
		CreditedQuota:   creditedQuota,
		CompletedAt:     completedAt,
		PaymentProvider: topUp.PaymentProvider,
	})
}

func buildRedemptionCompletedEvent(tx *gorm.DB, redemption *Redemption, invitee *User, completedAt int64) (*TopUpCompletedEvent, error) {
	inviterID, inviterGroup, err := rebateInviterIdentity(tx, invitee, fmt.Sprintf("redemption_id=%d", redemption.Id))
	if err != nil {
		return nil, err
	}
	return NewRedemptionCompletedEvent(TopUpCompletedEventInput{
		SourceOrderID: int64(redemption.Id),
		InviteeID:     int64(invitee.Id),
		InviterID:     inviterID,
		InviterGroup:  inviterGroup,
		CreditedQuota: int64(redemption.Quota),
		CompletedAt:   completedAt,
	})
}

func rebateInviterIdentity(tx *gorm.DB, invitee *User, source string) (*int64, string, error) {
	inviterGroup := "default"
	if invitee.InviterId <= 0 {
		return nil, inviterGroup, nil
	}
	inviter := &User{}
	if err := lockForUpdate(tx).Select("id", "group").Where("id = ?", invitee.InviterId).First(inviter).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", err
		}
		common.SysLog(fmt.Sprintf("rebate inviter missing; completing without inviter invitee_id=%d inviter_id=%d %s", invitee.Id, invitee.InviterId, source))
		return nil, inviterGroup, nil
	}
	value := int64(inviter.Id)
	if strings.TrimSpace(inviter.Group) != "" {
		inviterGroup = strings.TrimSpace(inviter.Group)
	}
	return &value, inviterGroup, nil
}

func quotaFromTopUpMoney(money float64) (int64, error) {
	if math.IsNaN(money) || math.IsInf(money, 0) || money <= 0 {
		return 0, ErrTopUpQuotaInvalid
	}
	return topUpQuotaFromDecimal(
		decimal.NewFromFloat(money).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
}

func quotaFromTopUpAmount(amount int64) (int64, error) {
	return CreditedQuotaFromTopUpAmount(amount, common.QuotaPerUnit)
}

func CreditedQuotaFromTopUpAmount(amount int64, quotaPerUnit float64) (int64, error) {
	if amount <= 0 || math.IsNaN(quotaPerUnit) || math.IsInf(quotaPerUnit, 0) || quotaPerUnit <= 0 {
		return 0, ErrTopUpQuotaInvalid
	}
	return topUpQuotaFromDecimal(
		decimal.NewFromInt(amount).Mul(decimal.NewFromFloat(quotaPerUnit)),
	)
}

func quotaFromTopUpCredits(quota int64) (int64, error) {
	return topUpQuotaFromDecimal(decimal.NewFromInt(quota))
}

func topUpQuotaFromDecimal(quota decimal.Decimal) (int64, error) {
	rounded := quota.Round(0)
	if !rounded.IsPositive() || rounded.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, ErrTopUpQuotaInvalid
	}
	return rounded.IntPart(), nil
}

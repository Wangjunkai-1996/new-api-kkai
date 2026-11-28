package service

import (
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// The canonical redemption event captures invitation attribution at credit
// time. The legacy Invitations scanner can only create a reward for users
// with a positive registered inviter. Require both facts for the local path.
func walletRefundRedemptionNoInviterTx(tx *gorm.DB, userID, currentInviterID int, lot model.WalletRefundFundingLot, redemptionID int) (bool, error) {
	if currentInviterID != 0 || userID <= 0 || lot.UserID != userID || redemptionID <= 0 || lot.TopUpID != 0 ||
		lot.SourceKey != "redemption:"+strconv.Itoa(redemptionID) {
		return false, nil
	}
	expected, err := model.NewRedemptionCompletedEvent(model.TopUpCompletedEventInput{
		SourceOrderID: int64(redemptionID), InviteeID: int64(userID),
		CreditedQuota: lot.TotalQuota, CompletedAt: lot.CompletedAt,
	})
	if err != nil {
		return false, nil
	}
	var outbox model.KKAIOutboxEvent
	err = tx.Select("payload").Where("event_key = ? AND topic = ? AND aggregate_id = ? AND status = ? AND delivered_at > 0 AND created_at = ?",
		expected.EventKey, model.KKAIOutboxTopicTopUpCompleted, strconv.Itoa(redemptionID), model.KKAIOutboxStatusDelivered, lot.CompletedAt).Take(&outbox).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A missing JSON field must remain distinguishable from an explicit null.
	unset := int64(-1)
	event := model.TopUpCompletedEvent{InviterID: &unset}
	return common.UnmarshalJsonStr(outbox.Payload, &event) == nil && event == *expected, nil
}

// WalletRefundRedemptionPrice values an offline refund to the redeemer at the
// current online tier. Its price fields describe wallet policy, not a receipt.
type WalletRefundRedemptionPrice struct {
	PriceNumerator   int64           `json:"-"`
	PriceDenominator int64           `json:"-"`
	OnlineMinor      int64           `json:"-"`
	RefundMinor      int64           `json:"-"`
	OnlinePrice      dto.WalletMoney `json:"online_price"`
	RegularUsage     dto.WalletMoney `json:"regular_usage"`
	Refund           dto.WalletMoney `json:"refund"`
}

func walletRefundRedemptionPrice(group string, lot model.WalletRefundFundingLot, occupiedMinor int64) *WalletRefundRedemptionPrice {
	unit := common.QuotaPerUnit
	if unit <= 0 || math.IsNaN(unit) || math.IsInf(unit, 0) || occupiedMinor < 0 ||
		lot.TotalQuota <= 0 || lot.ConsumedQuota < 0 || lot.ConsumedQuota > lot.TotalQuota ||
		lot.AvailableQuota != lot.TotalQuota-lot.ConsumedQuota || lot.ReservedQuota != 0 || lot.FrozenQuota != 0 || lot.ClearedQuota != 0 {
		return nil
	}
	// In token display the online request is the raw face value. In monetary
	// display only a whole purchase quantity whose credited quota matches
	// this lot can identify the original denomination's tier.
	unitDecimal := decimal.NewFromFloat(unit)
	quotaUnit := unitDecimal.Rat()
	input := lot.TotalQuota
	if operation_setting.GetQuotaDisplayType() != operation_setting.QuotaDisplayTypeTokens {
		face := decimal.NewFromInt(lot.TotalQuota).Div(unitDecimal).Round(0).BigInt()
		if !face.IsInt64() || face.Sign() <= 0 {
			return nil
		}
		input = face.Int64()
		// When one unit is sub-quota, neighboring purchase quantities can
		// round to the same face and select different prices.
		if unit < 1 {
			if below, _ := walletTopUpCreditedQuota(input - 1); below == lot.TotalQuota {
				return nil
			}
			if input < math.MaxInt64 {
				if above, _ := walletTopUpCreditedQuota(input + 1); above == lot.TotalQuota {
					return nil
				}
			}
		}
	}
	matched, err := walletTopUpCreditedQuota(input)
	if err != nil || matched != lot.TotalQuota {
		return nil
	}
	payable, regular := epayTopUpPrice(input, group, false)
	online := payable.Shift(2).Round(0).BigInt()
	if !online.IsInt64() || online.Sign() <= 0 || occupiedMinor > online.Int64() {
		return nil
	}
	// Cumulative regular-price usage is rounded up once to a fen, just as a
	// wallet refund rounds the residual down once to whole fen.
	price := new(big.Rat).Quo(regular.Shift(2).Rat(), quotaUnit)
	if price.Sign() <= 0 || !price.Num().IsInt64() || !price.Denom().IsInt64() {
		return nil
	}
	usage := new(big.Rat).Mul(price, big.NewRat(lot.ConsumedQuota, 1))
	used, rem := new(big.Int), new(big.Int)
	used.QuoRem(usage.Num(), usage.Denom(), rem)
	if rem.Sign() != 0 {
		used.Add(used, big.NewInt(1))
	}
	if !used.IsInt64() {
		return nil
	}
	refund := max(int64(0), online.Int64()-occupiedMinor-used.Int64())
	if lot.AvailableQuota == 0 {
		refund = 0
	}
	return &WalletRefundRedemptionPrice{
		PriceNumerator: price.Num().Int64(), PriceDenominator: price.Denom().Int64(),
		OnlineMinor: online.Int64(), RefundMinor: refund,
		OnlinePrice:  *model.WalletRefundMoney(online.Int64(), "CNY", 2),
		RegularUsage: *model.WalletRefundMoney(used.Int64(), "CNY", 2),
		Refund:       *model.WalletRefundMoney(refund, "CNY", 2),
	}
}

func walletRefundRedemptionPrices(group string, lots []model.WalletRefundFundingLot, verifiedIDs map[int64]int) map[int64]*WalletRefundRedemptionPrice {
	out := make(map[int64]*WalletRefundRedemptionPrice)
	// Read all tiers and account prices from one configuration revision.
	// A pure redemption lot has no verified cash transaction to reserve.
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	for _, lot := range lots {
		if verifiedIDs[lot.ID] == 0 {
			continue
		}
		if price := walletRefundRedemptionPrice(group, lot, 0); price != nil {
			out[lot.ID] = price
		}
	}
	return out
}

package model

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const tokenQuotaAdjustmentOperation = "token_quota_adjust"

var (
	ErrTokenQuotaInvalidRequest = errors.New("invalid token quota adjustment request")
	ErrTokenQuotaUnlimited      = errors.New("unlimited token quota cannot be adjusted")
	ErrTokenQuotaInsufficient   = errors.New("token quota is insufficient")
	ErrTokenQuotaOverflow       = errors.New("token quota exceeds the valid range")
	ErrTokenQuotaIdempotency    = errors.New("token quota idempotency conflict")
	ErrTokenQuotaUnavailable    = errors.New("token quota adjustment is unavailable")
)

type TokenQuotaAdjustmentInput struct {
	UserID    int
	TenantID  int64
	TokenID   int
	Action    string
	Quota     int64
	RequestID string
}

type TokenQuotaAdjustment struct {
	TokenID     int   `json:"token_id"`
	BeforeQuota int64 `json:"before_quota"`
	ChangeQuota int64 `json:"change_quota"`
	AfterQuota  int64 `json:"after_quota"`
	Replayed    bool  `json:"replayed"`
}

func TokenQuotaAdjustmentRequestKey(requestID string) string {
	return hex.EncodeToString(common.Sha256Raw([]byte(requestID)))
}

func TokenQuotaAdjustmentRequestHash(input TokenQuotaAdjustmentInput) string {
	value := fmt.Sprintf("%d|%d|%d|%s|%d", input.TenantID, input.UserID, input.TokenID, input.Action, input.Quota)
	return hex.EncodeToString(common.Sha256Raw([]byte(value)))
}

func validTokenQuotaRequestID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != ':' && r != '-' {
			return false
		}
	}
	return true
}

func ValidTokenQuotaRequestID(value string) bool {
	return validTokenQuotaRequestID(value)
}

func AdjustTokenQuota(ctx context.Context, input TokenQuotaAdjustmentInput) (*TokenQuotaAdjustment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if input.UserID <= 0 || input.TenantID < 0 || input.TokenID <= 0 ||
		(input.Action != "increase" && input.Action != "decrease") ||
		input.Quota <= 0 || input.Quota > int64(common.MaxQuota) ||
		!validTokenQuotaRequestID(input.RequestID) {
		return nil, ErrTokenQuotaInvalidRequest
	}
	if common.BatchUpdateEnabled {
		return nil, ErrTokenQuotaUnavailable
	}
	epoch, epochErr := common.CurrentCreditEpoch()
	if epochErr != nil {
		return nil, ErrTokenQuotaUnavailable
	}
	epochValue := common.CreditEpochLegacy
	if epoch != nil {
		epochValue = epoch.TargetEpoch + ":" + epoch.MigrationID
	}
	requestKey := TokenQuotaAdjustmentRequestKey(input.RequestID)
	requestHash := hex.EncodeToString(common.Sha256Raw([]byte(TokenQuotaAdjustmentRequestHash(input) + "|" + epochValue)))
	result := &TokenQuotaAdjustment{}
	var tokenKey string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var token Token
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND tenant_id = ?", input.TokenID, input.UserID, input.TenantID).First(&token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return gorm.ErrRecordNotFound
			}
			return fmt.Errorf("load token for quota adjustment: %w", err)
		}
		tokenKey = token.Key
		var existing KKAIIdempotencyKey
		lookupErr := lockForUpdate(tx).Where(map[string]any{
			"user_id": input.UserID, "operation": tokenQuotaAdjustmentOperation, "key": requestKey,
		}).First(&existing).Error
		if lookupErr == nil {
			if existing.RequestHash != requestHash || existing.ResourceType != "token_quota" || existing.ResourceID == "" {
				return ErrTokenQuotaIdempotency
			}
			before, parseErr := strconv.ParseInt(existing.ResourceID, 10, 64)
			if parseErr != nil || before < int64(common.MinQuota) || before > int64(common.MaxQuota) {
				return ErrTokenQuotaUnavailable
			}
			change := input.Quota
			if input.Action == "decrease" {
				change = -change
			}
			after := before + change
			if after < 0 || after > int64(common.MaxQuota) {
				return ErrTokenQuotaUnavailable
			}
			result = &TokenQuotaAdjustment{TokenID: input.TokenID, BeforeQuota: before, ChangeQuota: change, AfterQuota: after, Replayed: true}
			return nil
		}
		if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("load token quota idempotency record: %w", lookupErr)
		}
		reservation := KKAIIdempotencyKey{
			UserID: input.UserID, Operation: tokenQuotaAdjustmentOperation, Key: requestKey,
			RequestHash: requestHash, CreatedAt: common.GetTimestamp(), ExpiresAt: math.MaxInt64,
		}
		if err := tx.Create(&reservation).Error; err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return ErrTokenQuotaUnavailable
			}
			return fmt.Errorf("reserve token quota idempotency record: %w", err)
		}
		if token.UnlimitedQuota {
			return ErrTokenQuotaUnlimited
		}
		before := int64(token.RemainQuota)
		if before < int64(common.MinQuota) || before > int64(common.MaxQuota) {
			return ErrTokenQuotaUnavailable
		}
		change := input.Quota
		if input.Action == "decrease" {
			change = -change
		}
		after := before + change
		if after < 0 {
			return ErrTokenQuotaInsufficient
		}
		if after > int64(common.MaxQuota) {
			return ErrTokenQuotaOverflow
		}
		if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
			return fmt.Errorf("invalidate token quota cache: %w", cacheErr)
		}
		updates := map[string]any{"remain_quota": int(after)}
		if change > 0 && after > 0 && token.Status == common.TokenStatusExhausted &&
			(token.ExpiredTime == -1 || token.ExpiredTime > common.GetTimestamp()) {
			updates["status"] = common.TokenStatusEnabled
		}
		updated := tx.Model(&Token{}).Where("id = ? AND user_id = ? AND tenant_id = ? AND remain_quota = ?", token.Id, input.UserID, input.TenantID, token.RemainQuota).Updates(updates)
		if updated.Error != nil {
			return fmt.Errorf("update token quota: %w", updated.Error)
		}
		if updated.RowsAffected != 1 {
			return ErrTokenQuotaUnavailable
		}
		bound := tx.Model(&KKAIIdempotencyKey{}).Where("id = ? AND resource_id = ''", reservation.ID).
			Updates(map[string]any{"resource_type": "token_quota", "resource_id": strconv.FormatInt(before, 10)})
		if bound.Error != nil {
			return fmt.Errorf("bind token quota idempotency record: %w", bound.Error)
		}
		if bound.RowsAffected != 1 {
			return ErrTokenQuotaUnavailable
		}
		result = &TokenQuotaAdjustment{TokenID: input.TokenID, BeforeQuota: before, ChangeQuota: change, AfterQuota: after}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheErr := invalidateTokenCacheAfterMutation(tokenKey, nil); cacheErr != nil {
		return nil, fmt.Errorf("reconcile token quota cache: %w", cacheErr)
	}
	return result, nil
}

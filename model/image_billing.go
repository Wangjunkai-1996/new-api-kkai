package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const KKAIOutboxTopicImageBillingCacheReconcile = "image.billing.cache.reconcile.v1"

var (
	ErrImageBillingInvalidRequest           = errors.New("invalid image billing request")
	ErrImageBillingStateConflict            = errors.New("image billing state conflict")
	ErrImageBillingInsufficientWallet       = errors.New("insufficient wallet quota")
	ErrImageBillingNoActiveSubscription     = errors.New("no active subscription")
	ErrImageBillingInsufficientSubscription = errors.New("insufficient subscription quota")
)

type ImageBillingCacheReconcilePayload struct {
	GenerationID int64 `json:"generation_id"`
}

type ImageGenerationBillingMutation struct {
	Generation              *KKAIImageGeneration
	Applied                 bool
	PreviousQuota           int
	CurrentQuota            int
	SubscriptionAmountTotal int64
	SubscriptionAmountUsed  int64
	MembershipRecord        *MembershipBillingRecord
}

func ReserveImageGenerationBilling(
	ctx context.Context,
	db *gorm.DB,
	generationID int64,
	source string,
	quota int,
) (*ImageGenerationBillingMutation, error) {
	if db == nil || generationID <= 0 || quota < 0 || quota > math.MaxInt32 ||
		(source != TaskBillingSourceWallet && source != TaskBillingSourceSubscription) {
		return nil, ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var mutation *ImageGenerationBillingMutation
	err := MembershipTransactionWithDB(ctx, db, func(tx *gorm.DB) error {
		var err error
		mutation, err = ReserveImageGenerationBillingTx(tx, generationID, source, quota)
		return err
	})
	if err != nil {
		return nil, err
	}
	MembershipBillingAfterCommit(mutation.MembershipRecord)
	if mutation.Generation != nil {
		reconcileImageBillingCacheAfterCommit(ctx, db, mutation.Generation.ID)
	}
	return mutation, nil
}

// ReserveImageGenerationBillingTx mutates only the caller transaction; cache reconciliation remains in the durable outbox.
func ReserveImageGenerationBillingTx(tx *gorm.DB, generationID int64, source string, quota int) (*ImageGenerationBillingMutation, error) {
	if tx == nil || generationID <= 0 || quota < 0 || quota > math.MaxInt32 ||
		(source != TaskBillingSourceWallet && source != TaskBillingSourceSubscription) {
		return nil, ErrImageBillingInvalidRequest
	}
	mutation := &ImageGenerationBillingMutation{}
	generation, err := lockImageGenerationBillingRow(tx, generationID)
	if err != nil {
		return nil, err
	}
	mutation.Generation = generation
	mutation.PreviousQuota = generation.ReservedQuota
	mutation.CurrentQuota = generation.ReservedQuota
	if generation.Status != ImageGenerationStatusSubmitting {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingState != ImageGenerationBillingStatePending {
		if generation.BillingState == ImageGenerationBillingStateReserved &&
			generation.BillingSource == source && generation.ReservedQuota == quota {
			if err := loadImageSubscriptionSnapshot(tx, mutation); err != nil {
				return nil, err
			}
			return mutation, nil
		}
		return nil, ErrImageBillingStateConflict
	}

	effectiveQuota := quota
	if source == TaskBillingSourceSubscription && effectiveQuota <= 0 {
		effectiveQuota = 1
	}
	switch source {
	case TaskBillingSourceWallet:
		tracked, err := SetWalletRefundUsageTx(tx, generation.UserID, "image:"+strconv.FormatInt(generation.ID, 10), int64(effectiveQuota), "reserve")
		if errors.Is(err, ErrTaskBillingInsufficientWallet) {
			return nil, ErrImageBillingInsufficientWallet
		}
		if err != nil {
			return nil, err
		}
		if !tracked {
			err = reserveImageWallet(tx, generation.UserID, effectiveQuota)
		}
		if err != nil {
			return nil, err
		}
	case TaskBillingSourceSubscription:
		subscriptionID, total, used, err := reserveImageSubscription(
			tx, generation.UserID, effectiveQuota,
		)
		if err != nil {
			return nil, err
		}
		if err := reserveQualityAsyncFundingTx(tx, QualityAsyncFunding{
			BusinessKey: fmt.Sprintf("image:%d", generation.ID), UserID: generation.UserID,
			SubscriptionID: subscriptionID, Quota: int64(effectiveQuota),
		}); err != nil {
			return nil, err
		}
		generation.SubscriptionID = subscriptionID
		mutation.SubscriptionAmountTotal = total
		mutation.SubscriptionAmountUsed = used
	}
	generation.BillingSource = source
	generation.BillingState = ImageGenerationBillingStateReserved
	generation.ReservedQuota = effectiveQuota
	generation.HeartbeatAt = time.Now().Unix()
	generation.UpdatedAt = generation.HeartbeatAt
	if err := persistImageGenerationBillingMutation(tx, generation); err != nil {
		return nil, err
	}
	mutation.Applied = true
	mutation.CurrentQuota = effectiveQuota
	return mutation, nil
}

func MarkImageGenerationDispatching(
	ctx context.Context, db *gorm.DB, generationID int64,
) error {
	if db == nil || generationID <= 0 {
		return ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().Unix()
	updated := db.WithContext(ctx).Model(&KKAIImageGeneration{}).
		Where(
			"id = ? AND status = ? AND billing_state IN ?",
			generationID,
			ImageGenerationStatusSubmitting,
			[]string{ImageGenerationBillingStateReserved, ImageGenerationBillingStateProcessing},
		).
		Updates(map[string]any{
			"billing_state": ImageGenerationBillingStateProcessing,
			"heartbeat_at":  now,
			"updated_at":    now,
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return ErrImageBillingStateConflict
	}
	return nil
}

func TouchImageGeneration(
	ctx context.Context, db *gorm.DB, generationID int64,
) (bool, error) {
	if db == nil || generationID <= 0 {
		return false, ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().Unix()
	updated := db.WithContext(ctx).Model(&KKAIImageGeneration{}).
		Where("id = ? AND status = ?", generationID, ImageGenerationStatusSubmitting).
		Updates(map[string]any{"heartbeat_at": now, "updated_at": now})
	return updated.RowsAffected == 1, updated.Error
}

func SettleImageGenerationBilling(
	ctx context.Context, db *gorm.DB, generationID int64, targetQuota int,
) (*ImageGenerationBillingMutation, error) {
	return settleImageGenerationBilling(
		ctx, db, generationID, targetQuota, ImageGenerationStatusSubmitting,
	)
}

func SettleRecoveringImageGenerationBilling(
	ctx context.Context, db *gorm.DB, generationID int64, targetQuota int,
) (*ImageGenerationBillingMutation, error) {
	return settleImageGenerationBilling(
		ctx, db, generationID, targetQuota, ImageGenerationStatusRecovering,
	)
}

func settleImageGenerationBilling(
	ctx context.Context,
	db *gorm.DB,
	generationID int64,
	targetQuota int,
	expectedStatus string,
) (*ImageGenerationBillingMutation, error) {
	if db == nil || generationID <= 0 || targetQuota < 0 || targetQuota > math.MaxInt32 {
		return nil, ErrImageBillingInvalidRequest
	}
	if expectedStatus != ImageGenerationStatusSubmitting &&
		expectedStatus != ImageGenerationStatusRecovering {
		return nil, ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var mutation *ImageGenerationBillingMutation
	err := MembershipTransactionWithDB(ctx, db, func(tx *gorm.DB) error {
		var err error
		mutation, err = SettleImageGenerationBillingTx(tx, generationID, targetQuota, expectedStatus)
		return err
	})
	if err != nil {
		return nil, err
	}
	MembershipBillingAfterCommit(mutation.MembershipRecord)
	if mutation.Generation != nil {
		reconcileImageBillingCacheAfterCommit(ctx, db, mutation.Generation.ID)
	}
	return mutation, nil
}

// SettleImageGenerationBillingTx mutates only the caller transaction; cache reconciliation remains in the durable outbox.
func SettleImageGenerationBillingTx(tx *gorm.DB, generationID int64, targetQuota int, expectedStatus string) (*ImageGenerationBillingMutation, error) {
	if tx == nil || generationID <= 0 || targetQuota < 0 || targetQuota > math.MaxInt32 {
		return nil, ErrImageBillingInvalidRequest
	}
	if expectedStatus != ImageGenerationStatusSubmitting &&
		expectedStatus != ImageGenerationStatusRecovering {
		return nil, ErrImageBillingInvalidRequest
	}
	mutation := &ImageGenerationBillingMutation{}
	generation, err := lockImageGenerationBillingRow(tx, generationID)
	if err != nil {
		return nil, err
	}
	mutation.Generation = generation
	mutation.PreviousQuota = generation.ReservedQuota
	mutation.CurrentQuota = generation.ReservedQuota
	if generation.Status != expectedStatus {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingState == ImageGenerationBillingStateSettled {
		if generation.ReservedQuota != targetQuota {
			return nil, ErrImageBillingStateConflict
		}
		if err := loadImageSubscriptionSnapshot(tx, mutation); err != nil {
			return nil, err
		}
		return mutation, nil
	}
	accounting, err := imageGenerationAccountingInTransaction(tx, generationID)
	if err != nil || accounting.TargetQuota != targetQuota {
		if err != nil {
			return nil, err
		}
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingState != ImageGenerationBillingStateReserved &&
		generation.BillingState != ImageGenerationBillingStateProcessing {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingSource == MembershipSource || generation.BillingSource == ImageMembershipWalletSource {
		actual := max(targetQuota, accounting.AssessedQuota)
		record, err := SettleMembershipBillingTx(tx, MembershipImageBillingKey(generationID), int64(actual))
		if err != nil {
			return nil, err
		}
		if int(record.ChargedQuota) != targetQuota {
			return nil, ErrImageBillingStateConflict
		}
		mutation.MembershipRecord = record
	} else {
		if accounting.AssessedQuota != 0 {
			return nil, ErrImageBillingStateConflict
		}
		// Statistics update the payer later in this transaction. Take that
		// lock before the subscription, in the same order as refunds.
		if accounting.CountStatistics && generation.BillingSource == TaskBillingSourceSubscription {
			if err := lockForUpdate(tx).Select("id").Take(&User{}, generation.UserID).Error; err != nil {
				return nil, err
			}
		}
		if err := adjustImageFunding(tx, generation, targetQuota-generation.ReservedQuota, "settle"); err != nil {
			return nil, err
		}
	}
	now := time.Now().Unix()
	generation.BillingState = ImageGenerationBillingStateSettled
	generation.ReservedQuota = targetQuota
	generation.FinalQuota = targetQuota
	if err := captureQualityImageTx(tx, generation, false); err != nil {
		return nil, err
	}
	generation.HeartbeatAt = now
	generation.UpdatedAt = now
	if err := persistImageGenerationBillingMutation(tx, generation); err != nil {
		return nil, err
	}
	if err := applyImageGenerationAccountingStatistics(tx, generation, accounting); err != nil {
		return nil, err
	}
	mutation.Applied = true
	mutation.CurrentQuota = targetQuota
	if err := loadImageSubscriptionSnapshot(tx, mutation); err != nil {
		return nil, err
	}
	return mutation, nil
}

func RefundImageGenerationBilling(
	ctx context.Context, db *gorm.DB, generationID int64,
) (*ImageGenerationBillingMutation, error) {
	return refundImageGenerationBilling(
		ctx, db, generationID, ImageGenerationStatusSubmitting,
	)
}

func RefundRecoveringImageGenerationBilling(
	ctx context.Context, db *gorm.DB, generationID int64,
) (*ImageGenerationBillingMutation, error) {
	return refundImageGenerationBilling(
		ctx, db, generationID, ImageGenerationStatusRecovering,
	)
}

func refundImageGenerationBilling(
	ctx context.Context,
	db *gorm.DB,
	generationID int64,
	expectedStatus string,
) (*ImageGenerationBillingMutation, error) {
	if db == nil || generationID <= 0 {
		return nil, ErrImageBillingInvalidRequest
	}
	if expectedStatus != ImageGenerationStatusSubmitting &&
		expectedStatus != ImageGenerationStatusRecovering {
		return nil, ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var mutation *ImageGenerationBillingMutation
	err := MembershipTransactionWithDB(ctx, db, func(tx *gorm.DB) error {
		var err error
		mutation, err = RefundImageGenerationBillingTx(tx, generationID, expectedStatus)
		return err
	})
	if err != nil {
		return nil, err
	}
	MembershipBillingAfterCommit(mutation.MembershipRecord)
	if mutation.Generation != nil {
		reconcileImageBillingCacheAfterCommit(ctx, db, mutation.Generation.ID)
	}
	return mutation, nil
}

// RefundImageGenerationBillingTx mutates only the caller transaction; cache reconciliation remains in the durable outbox.
func RefundImageGenerationBillingTx(tx *gorm.DB, generationID int64, expectedStatus string) (*ImageGenerationBillingMutation, error) {
	if tx == nil || generationID <= 0 {
		return nil, ErrImageBillingInvalidRequest
	}
	if expectedStatus != ImageGenerationStatusSubmitting &&
		expectedStatus != ImageGenerationStatusRecovering {
		return nil, ErrImageBillingInvalidRequest
	}
	mutation := &ImageGenerationBillingMutation{}
	generation, err := lockImageGenerationBillingRow(tx, generationID)
	if err != nil {
		return nil, err
	}
	mutation.Generation = generation
	mutation.PreviousQuota = generation.ReservedQuota
	mutation.CurrentQuota = generation.ReservedQuota
	if generation.Status != expectedStatus {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingState == ImageGenerationBillingStateRefunded {
		return mutation, nil
	}
	if generation.BillingState != ImageGenerationBillingStatePending &&
		generation.BillingState != ImageGenerationBillingStateReserved &&
		generation.BillingState != ImageGenerationBillingStateProcessing {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingSource == MembershipSource || generation.BillingSource == ImageMembershipWalletSource {
		record, err := ReleaseMembershipBillingTx(tx, MembershipImageBillingKey(generationID))
		if err != nil {
			return nil, err
		}
		mutation.MembershipRecord = record
	} else if generation.BillingState != ImageGenerationBillingStatePending && (generation.ReservedQuota > 0 || generation.BillingSource == TaskBillingSourceWallet) {
		if err := adjustImageFunding(tx, generation, -generation.ReservedQuota, "release"); err != nil {
			return nil, err
		}
	}
	now := time.Now().Unix()
	generation.BillingState = ImageGenerationBillingStateRefunded
	generation.ReservedQuota = 0
	generation.FinalQuota = 0
	if err := captureQualityImageTx(tx, generation, true); err != nil {
		return nil, err
	}
	generation.HeartbeatAt = now
	generation.UpdatedAt = now
	if err := persistImageGenerationBillingMutation(tx, generation); err != nil {
		return nil, err
	}
	mutation.Applied = true
	mutation.CurrentQuota = 0
	return mutation, nil
}

func ReconcileImageGenerationBillingCache(
	ctx context.Context, db *gorm.DB, generationID int64,
) error {
	if db == nil || generationID <= 0 {
		return ErrImageBillingInvalidRequest
	}
	if !common.RedisEnabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var generation KKAIImageGeneration
	if err := db.WithContext(ctx).Select("id", "user_id", "billing_source").First(
		&generation, generationID,
	).Error; err != nil {
		return err
	}
	if generation.BillingSource != TaskBillingSourceWallet && generation.BillingSource != ImageMembershipWalletSource {
		return nil
	}
	var quota int64
	if err := db.WithContext(ctx).Model(&User{}).Where("id = ?", generation.UserID).
		Select("quota").Scan(&quota).Error; err != nil {
		return err
	}
	return updateUserQuotaCache(generation.UserID, quota)
}

func lockImageGenerationBillingRow(
	tx *gorm.DB, generationID int64,
) (*KKAIImageGeneration, error) {
	var generation KKAIImageGeneration
	if err := lockForUpdate(tx).Where("id = ?", generationID).First(&generation).Error; err != nil {
		return nil, err
	}
	return &generation, nil
}

func reserveImageWallet(tx *gorm.DB, userID int, quota int) error {
	if quota <= 0 {
		return nil
	}
	updated := tx.Model(&User{}).Where("id = ? AND quota >= ?", userID, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return ErrImageBillingInsufficientWallet
	}
	return nil
}

func reserveImageSubscription(
	tx *gorm.DB, userID int, quota int,
) (int, int64, int64, error) {
	now := common.GetTimestamp()
	var subscriptions []UserSubscription
	if err := lockForUpdate(tx).
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now).
		Order("end_time asc, id asc").Find(&subscriptions).Error; err != nil {
		return 0, 0, 0, err
	}
	if len(subscriptions) == 0 {
		return 0, 0, 0, ErrImageBillingNoActiveSubscription
	}
	for index := range subscriptions {
		subscription := &subscriptions[index]
		plan, err := getSubscriptionPlanByIdTx(tx, subscription.PlanId)
		if err != nil {
			return 0, 0, 0, err
		}
		if err := maybeResetUserSubscriptionWithPlanTx(tx, subscription, plan, now); err != nil {
			return 0, 0, 0, err
		}
		if subscription.AmountUsed < 0 || subscription.AmountUsed > math.MaxInt64-int64(quota) ||
			subscription.AmountTotal > 0 && subscription.AmountTotal-subscription.AmountUsed < int64(quota) {
			continue
		}
		subscription.AmountUsed += int64(quota)
		if err := tx.Save(subscription).Error; err != nil {
			return 0, 0, 0, err
		}
		return subscription.Id, subscription.AmountTotal, subscription.AmountUsed, nil
	}
	return 0, 0, 0, ErrImageBillingInsufficientSubscription
}

func adjustImageFunding(tx *gorm.DB, generation *KKAIImageGeneration, delta int, decision string) error {
	if generation.BillingSource == TaskBillingSourceWallet {
		tracked, err := SetWalletRefundUsageTx(tx, generation.UserID, "image:"+strconv.FormatInt(generation.ID, 10), int64(generation.ReservedQuota+delta), decision)
		if errors.Is(err, ErrTaskBillingInsufficientWallet) {
			return ErrImageBillingInsufficientWallet
		}
		if err != nil || tracked {
			return err
		}
	}
	if delta == 0 {
		return nil
	}
	if generation.BillingSource == TaskBillingSourceSubscription {
		var subscription UserSubscription
		if err := lockForUpdate(tx).Where("id = ?", generation.SubscriptionID).First(&subscription).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) && qualityFundingReady(tx) {
				return decreaseDeletedAsyncHoldTx(tx, 0, fmt.Sprintf("image:%d", generation.ID), generation.UserID,
					generation.SubscriptionID, 0, int64(generation.ReservedQuota), int64(delta))
			}
			return err
		}
		if subscription.UserId != generation.UserID {
			return ErrQualityReview
		}
		applied, err := qualityAsyncSubscriptionDeltaTx(tx, &subscription, 0, fmt.Sprintf("image:%d", generation.ID), generation.UserID, int64(generation.ReservedQuota), int64(delta))
		if err != nil {
			return err
		}
		if subscription.AmountUsed < 0 || applied > math.MaxInt64-subscription.AmountUsed {
			return ErrImageBillingInsufficientSubscription
		}
		used := subscription.AmountUsed + applied
		if used < 0 {
			used = 0
		}
		if subscription.AmountTotal > 0 && used > subscription.AmountTotal {
			return ErrImageBillingInsufficientSubscription
		}
		subscription.AmountUsed = used
		return tx.Save(&subscription).Error
	}
	if generation.BillingSource != TaskBillingSourceWallet {
		return ErrImageBillingStateConflict
	}
	if delta > 0 {
		return reserveImageWallet(tx, generation.UserID, delta)
	}
	return increaseUserQuotaWithDB(tx, generation.UserID, int64(-delta))
}

func persistImageGenerationBillingMutation(
	tx *gorm.DB, generation *KKAIImageGeneration,
) error {
	if tx == nil || generation == nil || generation.ID <= 0 {
		return ErrImageBillingInvalidRequest
	}
	if err := tx.Save(generation).Error; err != nil {
		return err
	}
	payload, err := common.Marshal(ImageBillingCacheReconcilePayload{
		GenerationID: generation.ID,
	})
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	event := KKAIOutboxEvent{
		EventKey: "image-billing-cache:" + strconv.FormatInt(generation.ID, 10) + ":" +
			generation.BillingState + ":" + strconv.Itoa(generation.ReservedQuota),
		Topic:       KKAIOutboxTopicImageBillingCacheReconcile,
		AggregateID: strconv.FormatInt(generation.ID, 10),
		Payload:     string(payload), Status: KKAIOutboxStatusPending,
		AvailableAt: now, CreatedAt: now,
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event).Error
}

func loadImageSubscriptionSnapshot(
	tx *gorm.DB, mutation *ImageGenerationBillingMutation,
) error {
	if mutation == nil || mutation.Generation == nil ||
		mutation.Generation.BillingSource != TaskBillingSourceSubscription ||
		mutation.Generation.SubscriptionID <= 0 {
		return nil
	}
	var subscription UserSubscription
	if err := tx.Where("id = ? AND user_id = ?", mutation.Generation.SubscriptionID, mutation.Generation.UserID).
		First(&subscription).Error; err != nil {
		// A settled image may have closed an already deleted hold. There is
		// no subscription balance left to display in this case.
		if errors.Is(err, gorm.ErrRecordNotFound) && mutation.Generation.BillingState == ImageGenerationBillingStateSettled && qualityFundingReady(tx) {
			return nil
		}
		return err
	}
	mutation.SubscriptionAmountTotal = subscription.AmountTotal
	mutation.SubscriptionAmountUsed = subscription.AmountUsed
	return nil
}

func reconcileImageBillingCacheAfterCommit(
	ctx context.Context, db *gorm.DB, generationID int64,
) {
	if err := ReconcileImageGenerationBillingCache(
		context.WithoutCancel(ctx), db, generationID,
	); err != nil {
		common.SysLog(fmt.Sprintf(
			"failed to reconcile image billing cache for generation %d: %s",
			generationID, err.Error(),
		))
	}
}

// ImageMembershipWalletSource distinguishes the new durable wallet authorization
// from legacy image wallet mutations without changing the existing table schema.
const ImageMembershipWalletSource = "member_wallet"

func MembershipImageBillingKey(generationID int64) string {
	return "image:" + strconv.FormatInt(generationID, 10)
}

func ReserveMembershipImageGenerationBilling(ctx context.Context, db *gorm.DB, generationID int64, input MembershipReservationInput) (*MembershipBillingRecord, error) {
	if db == nil || generationID <= 0 {
		return nil, ErrImageBillingInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var record *MembershipBillingRecord
	err := MembershipTransactionWithDB(ctx, db, func(tx *gorm.DB) error {
		var err error
		record, err = ReserveMembershipImageGenerationBillingTx(tx, generationID, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	MembershipBillingAfterCommit(record)
	return record, nil
}

// ReserveMembershipImageGenerationBillingTx shares the durable async acceptance
// transaction. The caller reconciles caches only after that transaction commits.
func ReserveMembershipImageGenerationBillingTx(tx *gorm.DB, generationID int64, input MembershipReservationInput) (*MembershipBillingRecord, error) {
	if tx == nil || generationID <= 0 {
		return nil, ErrImageBillingInvalidRequest
	}
	input.RequestID = MembershipImageBillingKey(generationID)
	input.Scope = MembershipBillingScopeImage
	generation, err := lockImageGenerationBillingRow(tx, generationID)
	if err != nil {
		return nil, err
	}
	if generation.UserID != input.UserID || generation.TokenID != input.TokenID || generation.Status != ImageGenerationStatusSubmitting {
		return nil, ErrImageBillingStateConflict
	}
	if generation.BillingState != ImageGenerationBillingStatePending && generation.BillingState != ImageGenerationBillingStateReserved {
		return nil, ErrImageBillingStateConflict
	}
	record, err := ReserveMembershipBillingTx(tx, input)
	if err != nil {
		return nil, err
	}
	if record.State != "reserved" {
		return nil, ErrImageBillingStateConflict
	}
	generation.BillingSource = MembershipSource
	if record.Source == MembershipWalletSource {
		generation.BillingSource = ImageMembershipWalletSource
	}
	generation.BillingState = ImageGenerationBillingStateReserved
	generation.ReservedQuota = int(record.ReservedQuota)
	generation.HeartbeatAt = common.GetTimestamp()
	generation.UpdatedAt = generation.HeartbeatAt
	if err := persistImageGenerationBillingMutation(tx, generation); err != nil {
		return nil, err
	}
	return record, nil
}

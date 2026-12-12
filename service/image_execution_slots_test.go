package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagepricing"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestImageExecutionSlotsResumeAndReplaceOnlyRejectedAttempts(t *testing.T) {
	ctx := context.Background()
	db := newImageAccountingRecoveryTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 77, Username: "slot-recovery", Password: "password", Quota: 1_000}).Error)
	generation := seedRecoverableImageGeneration(t, db, 77, 2)
	_, err := model.ReserveImageGenerationBilling(ctx, db, generation.ID, model.TaskBillingSourceWallet, 200)
	require.NoError(t, err)
	fence := imageExecutionFenceFixture(t, db, generation)
	require.NoError(t, db.Model(&model.KKAIOutboxEvent{}).Where("id = ?", fence.EventID).Update("topic", ImageGenerateSlotsTopic).Error)
	payload := ImageExecutionPayload{
		Version: 1,
		Submission: NormalizedImageStudioSubmission{
			UserID: generation.UserID, RequestedCount: generation.RequestedCount, Mode: ImageStudioModeGeneration,
		},
		SlotExecution: NewImageSlotExecution(generation.RequestedCount),
	}
	payload.SlotExecution.ChannelID = 3
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	envelope := "{\"future_field\":9007199254740993," + string(encoded[1:])
	require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).Update("payload", envelope).Error)

	first, err := BeginImageSlotAttempt(ctx, db, generation.ID, fence, 0, 3)
	require.NoError(t, err)
	require.NotEmpty(t, first.AttemptID)
	assert.Equal(t, ImageSlotPending, first.State)
	assert.Equal(t, 1, first.AttemptNumber)
	var stored model.KKAIImageExecution
	require.NoError(t, db.First(&stored, "generation_id = ?", generation.ID).Error)
	assert.Contains(t, stored.Payload, "\"future_field\":9007199254740993")
	assert.Equal(t, model.ImageGenerationExecutionDispatching, stored.State)
	input, err := GetImageGenerationInput(ctx, db, generation.UserID, generation.ID)
	require.NoError(t, err)
	assert.True(t, input.ReferencesAvailable)

	require.NoError(t, db.Model(&model.KKAIOutboxEvent{}).Where("id = ?", fence.EventID).Update("locked_by", "claim-2").Error)
	resumed := fence
	resumed.LockedBy = "claim-2"
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := model.ClaimImageGenerationExecutionTx(tx, generation.ID, resumed)
		return err
	}))
	_, err = BeginImageSlotAttempt(ctx, db, generation.ID, resumed, 0, 3)
	require.ErrorIs(t, err, ErrImageGenerationConflict)
	require.NoError(t, db.First(&stored, "generation_id = ?", generation.ID).Error)
	recovered, err := readImageSlotExecution(stored.Payload)
	require.NoError(t, err)
	assert.Equal(t, first, recovered.SlotExecution.Slots[0])
	require.ErrorIs(t, RecordImageSlotResult(ctx, db, generation.ID, fence, 0, first.AttemptID, ImageSlotRejected, 0), model.ErrImageExecutionFenceLost)
	require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 0, first.AttemptID, ImageSlotRejected, 0))
	require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 0, first.AttemptID, ImageSlotRejected, 0))
	second, err := BeginImageSlotAttempt(ctx, db, generation.ID, resumed, 0, 3)
	require.NoError(t, err)
	assert.NotEqual(t, first.AttemptID, second.AttemptID)
	assert.Equal(t, 2, second.AttemptNumber)
	require.ErrorIs(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 0, first.AttemptID, ImageSlotRejected, 0), ErrImageGenerationConflict)

	asset := model.KKAIImageAsset{GenerationID: &generation.ID, OwnerUserID: generation.UserID, Kind: model.ImageAssetKindOutput, State: model.ImageAssetStateReady, Position: 0, ObjectKey: "slot-output"}
	require.NoError(t, db.Create(&asset).Error)
	other, err := BeginImageSlotAttempt(ctx, db, generation.ID, resumed, 1, 3)
	require.NoError(t, err)
	require.ErrorIs(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 1, other.AttemptID, ImageSlotArchived, asset.ID), ErrImageGenerationConflict)
	require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 0, second.AttemptID, ImageSlotArchived, asset.ID))
	require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 0, second.AttemptID, ImageSlotArchived, asset.ID))
	_, err = BeginImageSlotAttempt(ctx, db, generation.ID, resumed, 0, 3)
	require.ErrorIs(t, err, ErrImageGenerationConflict)
	require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, resumed, 1, other.AttemptID, ImageSlotFailed, 0))
	_, err = BeginImageSlotAttempt(ctx, db, generation.ID, resumed, 1, 3)
	require.ErrorIs(t, err, ErrImageGenerationConflict)
}

func TestImageExecutionSlotsSettleActualDeliveryOnce(t *testing.T) {
	for _, payer := range []string{model.TaskBillingSourceWallet, model.MembershipSource} {
		t.Run(payer, func(t *testing.T) {
			ctx := context.Background()
			db := newImageAccountingRecoveryTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.KKAIImageGenerationReference{}))
			user := model.User{Id: 79, Username: "slot-billing", Password: "password", Quota: 1_000}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&model.Channel{Id: 3, Name: "slot-billing-channel", Key: "test-key", Status: 1, Type: 1}).Error)
			generation := seedRecoverableImageGeneration(t, db, user.Id, 2)
			snapshot := imagepricing.Snapshot{PolicyVersion: "test-v1", PolicyHash: "test-hash", Model: generation.Model,
				Size: "1024x1024", Tier: "1k", UnitPrice: 1, QuotaPerUnit: 100, GroupRatio: 1, RequestedCount: 2}
			reserved, charge := 200, 100
			var account model.MembershipAccount
			if payer == model.MembershipSource {
				require.NoError(t, db.AutoMigrate(&model.MembershipUserState{}, &model.MembershipAccount{}, &model.MembershipBillingRecord{}))
				reserved, charge = 100, 50
				account = model.MembershipAccount{UserID: user.Id, Status: model.MembershipActive, ExpiresAt: time.Now().Add(time.Hour).Unix(), AmountTotal: 1_000, AmountReserved: int64(reserved)}
				require.NoError(t, db.Create(&account).Error)
				memberImage := snapshot
				memberImage.GroupRatio = 0.5
				memberSnapshot, err := common.Marshal(types.MembershipPricing{Version: 1, GroupKey: "membership-test", Image: &memberImage})
				require.NoError(t, err)
				require.NoError(t, db.Create(&model.MembershipBillingRecord{
					RequestID: model.MembershipImageBillingKey(generation.ID), Scope: model.MembershipBillingScopeImage,
					UserID: user.Id, TokenID: generation.TokenID, AccountID: account.ID,
					Source: model.MembershipSource, GroupKey: "membership-test", State: "reserved",
					Snapshot: string(memberSnapshot), ReservedQuota: int64(reserved),
				}).Error)
				require.NoError(t, db.Model(&generation).Updates(map[string]any{
					"reserved_quota": reserved, "billing_source": model.MembershipSource, "billing_state": model.ImageGenerationBillingStateReserved,
				}).Error)
			} else {
				_, err := model.ReserveImageGenerationBilling(ctx, db, generation.ID, payer, reserved)
				require.NoError(t, err)
			}

			fence := imageExecutionFenceFixture(t, db, generation)
			payload := ImageExecutionPayload{
				Version: 1, ReservedQuota: reserved, SlotExecution: NewImageSlotExecution(2),
				Submission: NormalizedImageStudioSubmission{UserID: user.Id, TokenID: generation.TokenID, RequestedCount: 2},
				Quote:      ImageStudioQuoteClaims{ImagePricingSnapshot: &snapshot},
			}
			payload.SlotExecution.ChannelID = 3
			encoded, err := common.Marshal(payload)
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).Updates(map[string]any{
				"payload": string(encoded), "recovery_deadline_at": time.Now().Add(time.Minute).Unix(),
			}).Error)
			_, err = BeginImageSlotAttempt(ctx, db, generation.ID, fence, 0, 4)
			require.ErrorIs(t, err, ErrImageGenerationConflict)
			first, err := BeginImageSlotAttempt(ctx, db, generation.ID, fence, 0, 3)
			require.NoError(t, err)
			second, err := BeginImageSlotAttempt(ctx, db, generation.ID, fence, 1, 3)
			require.NoError(t, err)

			asset := model.KKAIImageAsset{GenerationID: &generation.ID, OwnerUserID: user.Id, State: model.ImageAssetStateReady,
				Kind: model.ImageAssetKindOutput, Position: 0, ObjectKey: "slot-billed-output"}
			require.NoError(t, db.Create(&asset).Error)
			require.ErrorIs(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 1), model.ErrImageAccountingNotReady)
			require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, fence, 0, first.AttemptID, ImageSlotArchived, asset.ID))
			require.ErrorIs(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 1), model.ErrImageAccountingNotReady)
			if payer == model.MembershipSource {
				require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).
					Update("recovery_deadline_at", time.Now().Add(-time.Minute).Unix()).Error)
			} else {
				require.NoError(t, RecordImageSlotResult(ctx, db, generation.ID, fence, 1, second.AttemptID, ImageSlotFailed, 0))
			}
			require.NoError(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 1))
			require.NoError(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 1))
			require.ErrorIs(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 2), model.ErrImageBillingStateConflict)
			accounting, err := model.GetImageGenerationAccounting(ctx, db, generation.ID)
			require.NoError(t, err)
			assert.Equal(t, charge, accounting.TargetQuota)
			assert.Equal(t, 3, accounting.LogParams.ChannelId)
			require.NoError(t, CompleteImageExecution(ctx, db, generation.ID, fence, ""))
			require.ErrorIs(t, PrepareImageSlotBatchBilling(ctx, db, &generation, &payload, fence, 1), model.ErrImageExecutionFenceLost)

			require.NoError(t, db.First(&generation, generation.ID).Error)
			assert.Equal(t, model.ImageGenerationStatusPartial, generation.Status)
			assert.Equal(t, charge, generation.FinalQuota)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 1, user.RequestCount)
			if payer == model.MembershipSource {
				require.NoError(t, db.First(&account, account.ID).Error)
				assert.EqualValues(t, charge, account.AmountUsed)
				assert.Zero(t, account.AmountReserved)
				assert.EqualValues(t, 1_000, user.Quota)
			} else {
				assert.EqualValues(t, 1_000-charge, user.Quota)
			}
		})
	}
}

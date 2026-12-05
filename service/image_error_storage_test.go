package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
)

func TestImageErrorDescriptionStoredFormat(t *testing.T) {
	d := &types.ImageErrorDescription{Reason: types.ImageErrorReferenceMIMEMismatch, Params: &types.ImageErrorParams{ReferenceIndex: 2, Declared: "png", Detected: "jpeg"}}
	stored := StoredImageErrorMessage(d, "legacy")
	require.Equal(t, d, readStoredImageError(stored))
	for _, bad := range []string{"legacy", stored[:len(stored)-1], strings.Repeat("a", 1025), strings.Replace(stored, ":v1:", ":v2:", 1), strings.Replace(stored, "jpeg", "invalid", 1), strings.Replace(stored, `"reason":`, `"REASON":`, 1), strings.Replace(stored, `"reason":`, `"extra":1,"reason":`, 1)} {
		require.Nil(t, readStoredImageError(bad))
	}
}

func TestImageErrorDescriptionAsyncReconciliation(t *testing.T) {
	ctx := context.Background()
	db := newImageAccountingRecoveryTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.KKAIImageGenerationReference{}))
	require.NoError(t, db.Create(&model.User{Id: 78, Username: "async-description", Password: "password", Quota: 1000}).Error)
	generation := seedRecoverableImageGeneration(t, db, 78, 1)
	_, err := model.ReserveImageGenerationBilling(ctx, db, generation.ID, model.TaskBillingSourceWallet, 300)
	require.NoError(t, err)
	fence := imageExecutionFenceFixture(t, db, generation)
	require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).Update("state", model.ImageGenerationExecutionDispatching).Error)
	d := &types.ImageErrorDescription{Reason: types.ImageErrorResponseFormatB64Only}
	stale := fence
	stale.LockedBy = "expired-worker"
	require.ErrorIs(t, MarkImageExecutionUnknownWithDescription(ctx, db, generation.ID, stale, "", "", d), model.ErrImageExecutionFenceLost)
	require.NoError(t, MarkImageExecutionUnknownWithDescription(ctx, db, generation.ID, fence, "", "", d))
	require.NoError(t, MarkImageExecutionUnknown(ctx, db, generation.ID, fence, "", ""))
	require.NoError(t, db.First(&generation, generation.ID).Error)
	require.Empty(t, generation.ErrorCode)
	require.Equal(t, model.ImageGenerationStatusSubmitting, generation.Status)
	require.Equal(t, d, readStoredImageError(generation.ErrorMessage))
	var user model.User
	require.NoError(t, db.First(&user, generation.UserID).Error)
	require.EqualValues(t, 700, user.Quota)
	require.NoError(t, CompleteImageExecution(ctx, db, generation.ID, fence, "upstream_outcome_unknown"))
	require.NoError(t, db.First(&generation, generation.ID).Error)
	require.Equal(t, model.ImageGenerationStatusUnknown, generation.Status)
	require.Equal(t, model.ImageGenerationBillingStateRefunded, generation.BillingState)
	require.Equal(t, d, readStoredImageError(generation.ErrorMessage))
}

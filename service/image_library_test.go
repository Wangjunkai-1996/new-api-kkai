package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestListImageGenerationsIsUserScopedAndReturnsMediaURLs(t *testing.T) {
	db := newImageLibraryTestDB(t)
	first := createImageLibraryGeneration(t, db, 7, "first")
	second := createImageLibraryGeneration(t, db, 7, "second")
	_ = createImageLibraryGeneration(t, db, 8, "other-user")
	asset := model.KKAIImageAsset{
		GenerationID: &second.ID, OwnerUserID: 7, Scope: model.ImageAssetScopeUser,
		Kind: model.ImageAssetKindOutput, State: model.ImageAssetStateReady,
		Position: 0, ObjectKey: "image/original", ThumbnailObjectKey: "image/thumbnail",
		ThumbnailState: model.ImageThumbnailStateReady, MIMEType: "image/png",
		SizeBytes: 100, Width: 10, Height: 10, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
	}
	require.NoError(t, db.Create(&asset).Error)

	page, err := ListImageGenerations(context.Background(), db, 7, ImageGenerationFilter{Limit: 1})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, second.ID, page.Items[0].ID)
	assert.Equal(t, fmt.Sprintf("%d", second.ID), page.NextCursor)
	require.Len(t, page.Items[0].Assets, 1)
	assert.Equal(t, "/api/image-studio/assets/1/content", page.Items[0].Assets[0].ContentURL)
	assert.Equal(t, "/api/image-studio/assets/1/content?variant=thumbnail", page.Items[0].Assets[0].ThumbnailURL)

	next, err := ListImageGenerations(context.Background(), db, 7, ImageGenerationFilter{Limit: 1, Cursor: page.NextCursor})
	require.NoError(t, err)
	require.Len(t, next.Items, 1)
	assert.Equal(t, first.ID, next.Items[0].ID)
}

func TestImageGenerationViewExposesUnknownExecutionStateWhileSubmitting(t *testing.T) {
	db := newImageLibraryTestDB(t)
	generation := createImageLibraryGeneration(t, db, 7, "unknown execution")
	require.NoError(t, db.Model(&model.KKAIImageGeneration{}).Where("id = ?", generation.ID).Updates(map[string]any{
		"status":        model.ImageGenerationStatusSubmitting,
		"billing_state": model.ImageGenerationBillingStateProcessing,
		"finished_at":   0,
		"error_code":    "image_rate_limited",
	}).Error)
	require.NoError(t, db.AutoMigrate(&model.KKAIImageExecution{}))
	require.NoError(t, db.Create(&model.KKAIImageExecution{
		GenerationID: generation.ID,
		State:        model.ImageGenerationExecutionUnknown,
		Payload:      `{"reserved_quota":75}`, RecoveryDeadlineAt: 1234567,
	}).Error)
	view, err := GetImageGenerationView(context.Background(), db, 7, generation.ID)
	require.NoError(t, err)
	assert.Equal(t, model.ImageGenerationStatusSubmitting, view.Status)
	assert.Equal(t, model.ImageGenerationExecutionUnknown, view.ExecutionState)
	page, err := ListImageGenerations(context.Background(), db, 7, ImageGenerationFilter{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, model.ImageGenerationExecutionUnknown, page.Items[0].ExecutionState)
	assert.EqualValues(t, 1234567, page.Items[0].RecoveryDeadlineAt)
	assert.Equal(t, "image_rate_limited", page.Items[0].ErrorCode)
	assert.Empty(t, page.Items[0].BillingOutcome)
	require.NoError(t, db.Model(&generation).Updates(map[string]any{"status": model.ImageGenerationStatusUnknown, "billing_state": model.ImageGenerationBillingStateRefunded}).Error)
	for _, tc := range []struct{ payload, want string }{
		{`{"reserved_quota":75}`, "refunded"}, {`{"reserved_quota":0}`, "no_charge"}, {`{}`, "no_charge"},
	} {
		require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).Update("payload", tc.payload).Error)
		final, err := GetImageGenerationView(context.Background(), db, 7, generation.ID)
		require.NoError(t, err)
		assert.Equal(t, tc.want, final.BillingOutcome)
		assert.Zero(t, final.RecoveryDeadlineAt)
	}

}

func TestListImageGenerationsFiltersByPromptModelAndRequestID(t *testing.T) {
	db := newImageLibraryTestDB(t)
	promptMatch := createImageLibraryGeneration(t, db, 7, "A neon city at dusk")
	modelMatch := createImageLibraryGeneration(t, db, 7, "A quiet forest")
	requestMatch := createImageLibraryGeneration(t, db, 7, "A paper boat")
	_ = createImageLibraryGeneration(t, db, 8, "A neon city at dusk")

	require.NoError(t, db.Model(&model.KKAIImageGeneration{}).
		Where("id = ?", modelMatch.ID).
		Updates(map[string]any{"model": "aurora-image"}).Error)
	require.NoError(t, db.Model(&model.KKAIImageGeneration{}).
		Where("id = ?", requestMatch.ID).
		Updates(map[string]any{"request_id": "receipt-needle"}).Error)

	tests := []struct {
		name  string
		query string
		want  int64
	}{
		{name: "prompt", query: "NEON CITY", want: promptMatch.ID},
		{name: "model", query: "AURORA-IMAGE", want: modelMatch.ID},
		{name: "request id", query: "RECEIPT-NEEDLE", want: requestMatch.ID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := ListImageGenerations(context.Background(), db, 7, ImageGenerationFilter{Query: tt.query})
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			assert.Equal(t, tt.want, page.Items[0].ID)
		})
	}
}

func TestDeleteImageGenerationSoftDeletesAndEnqueuesPhysicalDeletion(t *testing.T) {
	db := newImageLibraryTestDB(t)
	generation := createImageLibraryGeneration(t, db, 7, "delete")
	asset := model.KKAIImageAsset{
		GenerationID: &generation.ID, OwnerUserID: 7, Scope: model.ImageAssetScopeUser,
		Kind: model.ImageAssetKindOutput, State: model.ImageAssetStateReady,
		ObjectKey: "image/delete-original", ThumbnailObjectKey: "image/delete-thumbnail",
		ThumbnailState: model.ImageThumbnailStateReady, MIMEType: "image/png",
		SizeBytes: 10, Width: 1, Height: 1, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
	}
	require.NoError(t, db.Create(&asset).Error)

	require.NoError(t, DeleteImageGeneration(context.Background(), db, 7, generation.ID))
	require.ErrorIs(t, func() error {
		_, err := GetOwnedImageGeneration(context.Background(), db, 7, generation.ID)
		return err
	}(), ErrImageGenerationNotFound)
	require.NoError(t, db.First(&asset, asset.ID).Error)
	assert.Equal(t, model.ImageAssetStateDeleted, asset.State)
	assert.NotZero(t, asset.DeletedAt)
	var event model.KKAIOutboxEvent
	require.NoError(t, db.First(&event).Error)
	assert.Equal(t, ImageAssetDeleteTopic, event.Topic)
	assert.Contains(t, event.Payload, "image/delete-original")
}

func TestDeleteImageGenerationRejectsActiveRecoveryStates(t *testing.T) {
	db := newImageLibraryTestDB(t)
	for _, status := range []string{
		model.ImageGenerationStatusSubmitting,
		model.ImageGenerationStatusRecovering,
	} {
		t.Run(status, func(t *testing.T) {
			generation := createImageLibraryGeneration(t, db, 7, "active-"+status)
			require.NoError(t, db.Model(&model.KKAIImageGeneration{}).
				Where("id = ?", generation.ID).Update("status", status).Error)

			err := DeleteImageGeneration(context.Background(), db, 7, generation.ID)
			require.ErrorIs(t, err, ErrImageGenerationConflict)
			require.NoError(t, db.First(&generation, generation.ID).Error)
			assert.Zero(t, generation.DeletedAt)
			assert.Equal(t, status, generation.Status)
		})
	}
	var deletionEvents int64
	require.NoError(t, db.Model(&model.KKAIOutboxEvent{}).Where(
		"topic = ?", ImageAssetDeleteTopic,
	).Count(&deletionEvents).Error)
	assert.Zero(t, deletionEvents)
}

func TestDeleteImageGenerationCASRejectsConcurrentRecoveryClaim(t *testing.T) {
	db := newImageLibraryTestDB(t)
	generation := createImageLibraryGeneration(t, db, 7, "delete-recovery-race")
	injected := false
	callbackName := "test:image_generation_delete_recovery_race"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]any)
		if injected || !ok || tx.Statement.Table != (model.KKAIImageGeneration{}).TableName() {
			return
		}
		if _, deleting := updates["deleted_at"]; !deleting {
			return
		}
		injected = true
		if err := tx.Exec(
			"UPDATE kkai_image_generations SET status = ? WHERE id = ?",
			model.ImageGenerationStatusRecovering, generation.ID,
		).Error; err != nil {
			tx.AddError(err)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(callbackName) })

	err := DeleteImageGeneration(context.Background(), db, 7, generation.ID)
	require.ErrorIs(t, err, ErrImageGenerationConflict)
	require.True(t, injected)
	require.NoError(t, db.First(&generation, generation.ID).Error)
	assert.Equal(t, model.ImageGenerationStatusSucceeded, generation.Status)
	assert.Zero(t, generation.DeletedAt)
}

func TestImageCatalogAssetRequiresPublishedEnabledSample(t *testing.T) {
	db := newImageLibraryTestDB(t)
	now := time.Now().Unix()
	profile := model.KKAIImageModelProfile{
		Model: "gpt-image-1", DisplayName: "Image", SpecificationVersion: 1,
		Specification: `{"version":1,"parameters":[]}`, DefaultParameters: `{}`,
		Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Create(&profile).Error)
	asset := model.KKAIImageAsset{
		OwnerUserID: 1, Scope: model.ImageAssetScopeCatalog, Kind: model.ImageAssetKindSample,
		State: model.ImageAssetStateReady, ObjectKey: "catalog/image", ThumbnailState: model.ImageThumbnailStatePending,
		MIMEType: "image/png", SizeBytes: 10, Width: 1, Height: 1, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Create(&asset).Error)

	_, err := GetAuthorizedImageAsset(context.Background(), db, 7, false, asset.ID)
	require.ErrorIs(t, err, ErrImageAssetAccessDenied)
	require.NoError(t, db.Create(&model.KKAIImageSample{
		ModelProfileID: profile.ID, ImageAssetID: asset.ID, Title: "Sample", Prompt: "Prompt",
		ModelVersion: 1, Parameters: `{}`, Category: "general", Status: model.ImageSampleStatusPublished,
		CreatedAt: now, UpdatedAt: now,
	}).Error)
	authorized, err := GetAuthorizedImageAsset(context.Background(), db, 7, false, asset.ID)
	require.NoError(t, err)
	assert.Equal(t, asset.ID, authorized.ID)
}

func newImageLibraryTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:image-library-%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.KKAIImageModelProfile{}, &model.KKAIImageSample{}, &model.KKAIImageGeneration{},
		&model.KKAIImageAsset{}, &model.KKAIOutboxEvent{},
	))
	return db
}

func createImageLibraryGeneration(t *testing.T, db *gorm.DB, userID int, prompt string) model.KKAIImageGeneration {
	t.Helper()
	now := time.Now().Unix()
	generation := model.KKAIImageGeneration{
		UserID: userID, TokenID: 1, ModelProfileID: 1, SpecificationVersion: 1,
		Model: "gpt-image-1", Prompt: prompt, Parameters: `{}`,
		RequestHash: fmt.Sprintf("%064d", time.Now().UnixNano()),
		RequestID:   fmt.Sprintf("request-%d", time.Now().UnixNano()), Status: model.ImageGenerationStatusSucceeded,
		RequestedCount: 1, SucceededCount: 1, BillingState: model.ImageGenerationBillingStateSettled,
		StartedAt: now, FinishedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Create(&generation).Error)
	return generation
}

package service

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestImageAsyncUnconfirmedUploadCannotChargeAfterRefund(t *testing.T) {
	c, info, db, g := newImageStudioDeliveryBillingFixture(t, 9181, 1, 300)
	require.NoError(t, db.AutoMigrate(&model.KKAIImageGenerationReference{}))
	require.NoError(t, db.First(&g, g.ID).Error)
	fence := imageExecutionFenceFixture(t, db, g)
	ctx := WithImageExecutionFence(context.Background(), g.ID, fence)
	c.Request = c.Request.WithContext(ctx)
	info.ImagePricingSnapshot = imageStudioQuoteTestSnapshot(&NormalizedImageStudioSubmission{
		Model: g.Model, RequestedCount: 1, RelayRequest: &dto.ImageRequest{Size: "1024x1024"},
	})
	payload, err := common.Marshal(ImageExecutionPayload{Version: 1, ReservedQuota: g.ReservedQuota, Quote: ImageStudioQuoteClaims{ImagePricingSnapshot: info.ImagePricingSnapshot}})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", g.ID).Updates(map[string]any{
		"state": model.ImageGenerationExecutionDispatching, "dispatch_channel_id": 3, "payload": string(payload),
	}).Error)
	require.NoError(t, PrepareImageStudioBillingCommit(c, info, 1, model.RecordConsumeLogParams{ChannelId: 3, TokenId: g.TokenID, ModelName: g.Model, Quota: 300}))
	body := imageArchiveTestPNG(t, 2, 1)
	store := &imagePipelineStore{putErr: context.DeadlineExceeded}
	pipeline, err := NewImageAssetPipeline(db, store, NewHTTPImageArchiveFetcher(t.TempDir()), 1<<20, 100)
	require.NoError(t, err)
	_, err = pipeline.ArchiveAsyncDelivery(c, g, []ImageRelayResult{{Base64: base64.StdEncoding.EncodeToString(body)}})
	require.ErrorIs(t, err, model.ErrImageAccountingNotReady)
	var asset model.KKAIImageAsset
	require.NoError(t, db.Where("generation_id = ?", g.ID).First(&asset).Error)
	require.Equal(t, model.ImageAssetStateStaging, asset.State)
	require.NotEmpty(t, asset.SHA256)
	_, err = model.GetImageGenerationAccounting(ctx, db, g.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// If cleanup has claimed the object, even a successful late read cannot
	// turn it into a billable download. The terminal refund wins permanently.
	require.NoError(t, db.Model(&model.KKAIOutboxEvent{}).Where("event_key = ?", imageAssetPutCompensationEventKey(asset.ID)).Update("locked_by", "cleanup").Error)
	require.ErrorIs(t, completeImageExecution(ctx, db, g.ID, fence, "", nil, []model.KKAIImageAsset{asset}), model.ErrImageAccountingNotReady)
	require.NoError(t, CompleteImageExecution(ctx, db, g.ID, fence, "upstream_outcome_unknown"))
	require.ErrorIs(t, completeImageExecution(ctx, db, g.ID, fence, "", nil, []model.KKAIImageAsset{asset}), model.ErrImageExecutionFenceLost)
	require.NoError(t, db.First(&g, g.ID).Error)
	assert.Equal(t, model.ImageGenerationBillingStateRefunded, g.BillingState)
	require.NoError(t, db.First(&asset, asset.ID).Error)
	assert.Equal(t, model.ImageAssetStateDeleted, asset.State)
	var user model.User
	require.NoError(t, db.First(&user, g.UserID).Error)
	assert.EqualValues(t, 1000, user.Quota)
	assert.Zero(t, user.UsedQuota)
	_, err = model.GetImageGenerationAccounting(ctx, db, g.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

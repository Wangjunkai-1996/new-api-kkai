package controller

import (
	"context"
	"encoding/base64"
	"errors"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagepricing"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestImageAsyncSlotsRecoverLostResponseAndSettlePartialOnce(t *testing.T) {
	if os.Getenv(imageSlotTestChildEnvironment) != "1" {
		testName := t.Name()
		for _, membership := range []bool{false, true} {
			payer := "wallet"
			if membership {
				payer = "membership"
			}
			t.Run(payer, func(t *testing.T) {
				runImageSlotTestChild(t, testName, membership)
			})
		}
		return
	}
	service.InitHttpClient()
	service.InitTokenEncoders()
	db, request, normalized := newImageAsyncAcceptanceFixture(t)
	output := imageStudioEditTestPNG(t, color.RGBA{G: 0x80, A: 0xff})
	puts := newImageSlotTestStorage(t, output)

	var channel model.Channel
	require.NoError(t, db.First(&channel).Error)
	var mu sync.Mutex
	var postIDs []string
	lookupCounts := make(map[string]int)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+channel.Key, r.Header.Get("Authorization"))
		if r.Method == http.MethodGet {
			assert.True(t, strings.HasPrefix(r.URL.Path, "/v1/images/attempts/"))
			id := strings.TrimPrefix(r.URL.Path, "/v1/images/attempts/")
			mu.Lock()
			first := len(postIDs) > 0 && id == postIDs[0]
			lookupCounts[id]++
			mu.Unlock()
			w.Header().Set(service.ImageAttemptProtocolHeader, "1")
			if first {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"state":"ready","data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(output)+`"}]}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		id := assertImageSlotTestPOST(t, r)
		mu.Lock()
		postIDs = append(postIDs, id)
		mu.Unlock()
		dropImageSlotTestResponse(t, w)
	}))
	t.Cleanup(gateway.Close)
	require.NoError(t, db.Model(&channel).Update("base_url", gateway.URL).Error)
	model.InitChannelCache()
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", gateway.URL)
	t.Setenv("KKAI_IMAGE_SLOT_MODELS", request.Model)
	t.Setenv("KKAI_IMAGE_SLOT_CHANNEL_ID", strconv.Itoa(channel.Id))
	request.Parameters = map[string]any{"count": 2}
	var err error
	normalized, err = service.NormalizeAsyncImageSubmission(context.Background(), db, normalized.UserID, request)
	require.NoError(t, err)
	normalized.RelayRequest.Size = "1024x1024"
	pricing := &imagepricing.Snapshot{
		PolicyVersion: "test", PolicyHash: strings.Repeat("a", 64), Model: request.Model, Size: "1024x1024",
		Tier: "1k", UnitPrice: 3, QuotaPerUnit: 100, GroupRatio: 1, RequestedCount: 2,
	}
	var memberPricing *types.MembershipPricing
	var account model.MembershipAccount
	reservedWallet, finalWallet, finalCharge := 400, 700, 300
	if model.MembershipEnabled() {
		require.NoError(t, db.AutoMigrate(model.MembershipModels()...))
		require.NoError(t, db.Create(&model.MembershipCatalogState{ID: 1, ReleaseID: 1}).Error)
		account = model.MembershipAccount{UserID: normalized.UserID, ReleaseID: 1, Revision: 1, Status: model.MembershipActive,
			ExpiresAt: time.Now().Add(time.Hour).Unix(), AmountTotal: 1000}
		require.NoError(t, db.Create(&account).Error)
		require.NoError(t, db.Create(&model.MembershipUserState{UserID: account.UserID, CurrentAccountID: account.ID}).Error)
		memberPricing = &types.MembershipPricing{
			Version: 1, GroupKey: service.ImageStudioTokenGroup, ModelName: request.Model,
			ReleaseID: account.ReleaseID, AccountID: account.ID, AccountRevision: account.Revision,
			BaseRatio: 1, WalletRatio: 1, Discount: 0.5, MaximumBeforeGroup: 600, Image: pricing,
			Price: types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		}
		reservedWallet, finalWallet, finalCharge = 1000, 1000, 150
	}
	quote, err := service.NewImageStudioQuote(normalized, 600, map[string]float64{"n": 2}, pricing, memberPricing)
	require.NoError(t, err)
	request.QuoteToken, normalized.QuoteToken = quote.QuoteToken, quote.QuoteToken
	generation, err := service.AcceptAsyncImageSubmission(context.Background(), db, request, normalized, "slot-test", "slot-request", "127.0.0.1")
	require.NoError(t, err)
	event, runClaim := newImageSlotTestWorker(t, db)
	require.Equal(t, 1, runClaim("first-worker").Deferred)
	require.Equal(t, 1, runClaim("restarted-worker").Deferred)
	require.EqualValues(t, 1, puts.Load())
	require.Equal(t, 1, runClaim("check-missing").Deferred)
	mu.Lock()
	observed := append([]string(nil), postIDs...)
	mu.Unlock()
	require.Len(t, observed, 2)
	require.NotEqual(t, observed[0], observed[1])
	require.NoError(t, db.First(generation, generation.ID).Error)
	require.Equal(t, model.ImageGenerationStatusSubmitting, generation.Status)
	var user model.User
	require.NoError(t, db.First(&user, generation.UserID).Error)
	require.EqualValues(t, reservedWallet, user.Quota)

	deadline := time.Now().Add(-time.Second).Unix()
	require.NoError(t, db.Model(&model.KKAIImageExecution{}).Where("generation_id = ?", generation.ID).Updates(map[string]any{
		"execution_deadline_at": deadline, "recovery_deadline_at": deadline,
	}).Error)
	require.Equal(t, 1, runClaim("deadline-worker").Delivered)
	require.NoError(t, db.First(generation, generation.ID).Error)
	require.Equal(t, model.ImageGenerationStatusPartial, generation.Status)
	require.Equal(t, 1, generation.SucceededCount)
	require.Equal(t, finalCharge, generation.FinalQuota)
	require.NoError(t, db.Model(event).Updates(map[string]any{"status": model.KKAIOutboxStatusPending, "locked_at": 0, "locked_by": ""}).Error)
	require.Equal(t, 1, runClaim("lost-completion-ack").Delivered)
	require.NoError(t, db.First(&user, generation.UserID).Error)
	require.EqualValues(t, finalWallet, user.Quota)
	require.Equal(t, 1, user.RequestCount)
	if account.ID > 0 {
		require.NoError(t, db.First(&account, account.ID).Error)
		require.EqualValues(t, finalCharge, account.AmountUsed)
		require.Zero(t, account.AmountReserved)
	}
	require.EqualValues(t, 1, puts.Load())
	mu.Lock()
	assert.Equal(t, observed, postIDs)
	assert.Positive(t, lookupCounts[observed[0]])
	assert.Positive(t, lookupCounts[observed[1]])
	mu.Unlock()
}

func TestImageAsyncSlotsRecoverFourOutputsAfterArchiveWriteFailure(t *testing.T) {
	if os.Getenv(imageSlotTestChildEnvironment) != "1" {
		runImageSlotTestChild(t, t.Name(), false)
		return
	}
	service.InitHttpClient()
	service.InitTokenEncoders()
	db, request, normalized := newImageAsyncAcceptanceFixture(t)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", normalized.UserID).Update("quota", 2000).Error)
	output := imageStudioEditTestPNG(t, color.RGBA{B: 0x80, A: 0xff})
	puts := newImageSlotTestStorage(t, output)
	var channel model.Channel
	require.NoError(t, db.First(&channel).Error)
	var mu sync.Mutex
	var postIDs []string
	lookupCounts := make(map[string]int)
	var firstReady atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+channel.Key, r.Header.Get("Authorization"))
		if r.Method != http.MethodGet {
			id := assertImageSlotTestPOST(t, r)
			mu.Lock()
			postIDs = append(postIDs, id)
			mu.Unlock()
			dropImageSlotTestResponse(t, w)
			return
		}
		assert.True(t, strings.HasPrefix(r.URL.Path, "/v1/images/attempts/"))
		id := strings.TrimPrefix(r.URL.Path, "/v1/images/attempts/")
		mu.Lock()
		index := -1
		for i, observed := range postIDs {
			if id == observed {
				index = i
				break
			}
		}
		lookupCounts[id]++
		mu.Unlock()
		w.Header().Set(service.ImageAttemptProtocolHeader, "1")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case index < 0:
			w.WriteHeader(http.StatusNotFound)
		case index == 0 && !firstReady.Load():
			_, _ = io.WriteString(w, `{"state":"pending"}`)
		case index == 1:
			_, _ = io.WriteString(w, `{"state":"unsubmitted"}`)
		default:
			_, _ = io.WriteString(w, `{"state":"ready","data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(output)+`"}]}`)
		}
	}))
	t.Cleanup(gateway.Close)
	require.NoError(t, db.Model(&channel).Update("base_url", gateway.URL).Error)
	model.InitChannelCache()
	t.Setenv("KKAI_IMAGE_OUTCOME_GATEWAY_ORIGIN", gateway.URL)
	t.Setenv("KKAI_IMAGE_SLOT_MODELS", request.Model)
	t.Setenv("KKAI_IMAGE_SLOT_CHANNEL_ID", strconv.Itoa(channel.Id))
	request.Parameters = map[string]any{"count": 4}
	normalized, err := service.NormalizeAsyncImageSubmission(context.Background(), db, normalized.UserID, request)
	require.NoError(t, err)
	normalized.RelayRequest.Size = "1024x1024"
	pricing := &imagepricing.Snapshot{
		PolicyVersion: "test", PolicyHash: strings.Repeat("a", 64), Model: request.Model, Size: "1024x1024",
		Tier: "1k", UnitPrice: 3, QuotaPerUnit: 100, GroupRatio: 1, RequestedCount: 4,
	}
	quote, err := service.NewImageStudioQuote(normalized, 1200, map[string]float64{"n": 4}, pricing)
	require.NoError(t, err)
	request.QuoteToken, normalized.QuoteToken = quote.QuoteToken, quote.QuoteToken
	generation, err := service.AcceptAsyncImageSubmission(context.Background(), db, request, normalized, "four-slots-test", "four-slots-request", "127.0.0.1")
	require.NoError(t, err)
	event, runClaim := newImageSlotTestWorker(t, db)
	readSlots := func() []service.ImageExecutionSlot {
		t.Helper()
		var execution model.KKAIImageExecution
		require.NoError(t, db.First(&execution, "generation_id = ?", generation.ID).Error)
		var payload service.ImageExecutionPayload
		require.NoError(t, common.UnmarshalJsonStr(execution.Payload, &payload))
		require.NotNil(t, payload.SlotExecution)
		require.Len(t, payload.SlotExecution.Slots, 4)
		return payload.SlotExecution.Slots
	}
	for i := range 4 {
		require.Equal(t, 1, runClaim("first-attempt-"+strconv.Itoa(i)).Deferred)
	}
	slots := readSlots()
	require.Equal(t, service.ImageSlotPending, slots[0].State)
	require.Equal(t, service.ImageSlotRejected, slots[1].State)
	require.Equal(t, service.ImageSlotArchived, slots[2].State)
	require.Equal(t, service.ImageSlotPending, slots[3].State)
	for _, slot := range slots {
		require.Equal(t, 1, slot.AttemptNumber)
	}
	require.Equal(t, 1, runClaim("retry-confirmed-rejection").Deferred)
	afterRetry := readSlots()
	mu.Lock()
	observed := append([]string(nil), postIDs...)
	mu.Unlock()
	require.Len(t, observed, 5)
	for i, slot := range slots {
		require.Equal(t, observed[i], slot.AttemptID)
		if i != 1 {
			require.Equal(t, slot.AttemptID, afterRetry[i].AttemptID)
		}
	}
	require.NotContains(t, observed[:4], afterRetry[1].AttemptID)
	require.Equal(t, observed[4], afterRetry[1].AttemptID)
	require.Equal(t, 2, afterRetry[1].AttemptNumber)
	require.EqualValues(t, 2, puts.Load())

	// Lose the slot write after the archive has been marked ready. The next
	// claim must recognize that asset even if this attempt can no longer be read.
	var injectedWriteFailure atomic.Bool
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("image-slots-lose-archive-write", func(tx *gorm.DB) {
		fields, ok := tx.Statement.Dest.(map[string]any)
		if ok && tx.Statement.Table == "kkai_image_executions" && fields["payload"] != nil && injectedWriteFailure.CompareAndSwap(false, true) {
			tx.AddError(errors.New("simulated loss of slot update after archive"))
		}
	}))
	firstReady.Store(true)
	require.Equal(t, 1, runClaim("archive-slot-write-fails").Deferred)
	require.True(t, injectedWriteFailure.Load())
	require.NoError(t, db.Callback().Update().Remove("image-slots-lose-archive-write"))
	var archived model.KKAIImageAsset
	require.NoError(t, db.Where("generation_id = ? AND position = ? AND state = ?", generation.ID, 0, model.ImageAssetStateReady).Take(&archived).Error)
	require.Equal(t, service.ImageSlotPending, readSlots()[0].State)
	require.EqualValues(t, 3, puts.Load())
	mu.Lock()
	firstLookups := lookupCounts[observed[0]]
	mu.Unlock()

	require.Equal(t, 1, runClaim("takeover-recognizes-archive").Delivered)
	require.NoError(t, db.First(generation, generation.ID).Error)
	require.Equal(t, model.ImageGenerationStatusSucceeded, generation.Status)
	require.Equal(t, 4, generation.SucceededCount)
	require.Equal(t, 1200, generation.FinalQuota)
	completed := readSlots()
	require.Equal(t, archived.ID, completed[0].AssetID)
	for _, slot := range completed {
		require.Equal(t, service.ImageSlotArchived, slot.State)
		require.Positive(t, slot.AssetID)
	}
	require.NoError(t, db.Model(event).Updates(map[string]any{"status": model.KKAIOutboxStatusPending, "locked_at": 0, "locked_by": ""}).Error)
	require.Equal(t, 1, runClaim("lost-completion-ack").Delivered)
	var user model.User
	require.NoError(t, db.First(&user, generation.UserID).Error)
	require.EqualValues(t, 800, user.Quota)
	require.Equal(t, 1, user.RequestCount)
	require.EqualValues(t, 4, puts.Load())
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, observed, postIDs)
	assert.Equal(t, firstLookups, lookupCounts[observed[0]])
}

const imageSlotTestChildEnvironment = "KKAI_IMAGE_SLOT_INTEGRATION_CHILD"

func runImageSlotTestChild(t *testing.T, testName string, membership bool) {
	t.Helper()
	// Runtime object storage caches its client for the life of the process.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+testName+"$", "-test.timeout=20s")
	command.Env = append(os.Environ(), imageSlotTestChildEnvironment+"=1", "KKAI_MEMBERSHIP_ENABLED="+strconv.FormatBool(membership))
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func newImageSlotTestStorage(t *testing.T, output []byte) *atomic.Int32 {
	t.Helper()
	var puts atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "image/png", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, output, body)
		puts.Add(1)
		w.Header().Set("ETag", `"slot-image"`)
	}))
	t.Cleanup(storage.Close)
	t.Setenv("VIDEO_STUDIO_R2_ENDPOINT", storage.URL)
	t.Setenv("VIDEO_STUDIO_R2_REGION", "auto")
	t.Setenv("VIDEO_STUDIO_R2_BUCKET", "image-test")
	t.Setenv("VIDEO_STUDIO_R2_ACCESS_KEY_ID", "test-access-key")
	t.Setenv("VIDEO_STUDIO_R2_SECRET_ACCESS_KEY", "test-secret-key")
	t.Setenv("VIDEO_STUDIO_R2_ACCESS_KEY_ID_FILE", "")
	t.Setenv("VIDEO_STUDIO_R2_SECRET_ACCESS_KEY_FILE", "")
	return &puts
}

func assertImageSlotTestPOST(t *testing.T, r *http.Request) string {
	t.Helper()
	assert.Equal(t, http.MethodPost, r.Method)
	assert.Equal(t, "/v1/images/generations", r.URL.Path)
	id := r.Header.Get(service.ImageAttemptIDHeader)
	parsed, err := uuid.Parse(id)
	assert.NoError(t, err)
	assert.Equal(t, uuid.Version(4), parsed.Version())
	var body struct {
		Count int `json:"n"`
	}
	assert.NoError(t, common.DecodeJson(r.Body, &body))
	assert.Equal(t, 1, body.Count)
	return id
}

func dropImageSlotTestResponse(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if assert.NoError(t, err) {
		_ = conn.Close()
	}
}

func newImageSlotTestWorker(t *testing.T, db *gorm.DB) (*model.KKAIOutboxEvent, func(string) *service.KKAIOutboxBatchResult) {
	t.Helper()
	var event model.KKAIOutboxEvent
	require.NoError(t, db.Where("topic = ?", service.ImageGenerateSlotsTopic).Take(&event).Error)
	leader := model.KKAIJobLease{LeaseName: "image-slots-test", Holder: "writer", Fence: 1, LeaseUntil: time.Now().Add(time.Minute).Unix()}
	require.NoError(t, db.Create(&leader).Error)
	workerCtx := service.WithImageWorkerLease(context.Background(), leader)
	return &event, func(worker string) *service.KKAIOutboxBatchResult {
		t.Helper()
		require.NoError(t, db.Model(&event).Update("available_at", time.Now().Unix()).Error)
		processor := service.NewKKAIOutboxProcessor(db, worker)
		require.NoError(t, processor.Register(service.ImageGenerateSlotsTopic, runImageGenerationEvent))
		result, err := processor.ProcessBatch(workerCtx, 1)
		require.NoError(t, err)
		return result
	}
}

package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	host "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func qualityProviderLedger(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupRelayChannelDB(t)
	batch, redis, consume := common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled = false, false, false
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	t.Cleanup(func() {
		t.Setenv("KKAI_QUALITY_ENABLED", "0")
		require.NoError(t, model.InitQuality(db))
		common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled = batch, redis, consume
	})
	require.NoError(t, db.AutoMigrate(model.MembershipModels()...))
	require.NoError(t, db.AutoMigrate(
		&kkaimigrate.AppliedMigration{}, &model.User{}, &model.Token{}, &model.UserSubscription{},
		&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.Task{},
		&model.KKAIImageGeneration{}, &model.KKAIOutboxEvent{}, &model.KKAIJobLease{},
	))
	require.NoError(t, db.Migrator().CreateTable(model.QualityModels()...))
	require.NoError(t, db.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
	require.NoError(t, model.InitQuality(db))
	require.NoError(t, db.Create(&model.User{Id: 81, Username: "local", Quota: 1_000_000, Group: "default"}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 82, UserId: 81, Key: "test", RemainQuota: 1000}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 83, Name: "loopback"}).Error)
	require.NoError(t, db.Create(&model.QualityPolicy{GroupKey: "default", GroupUID: "uid-default", Mode: "covered", PolicyVersion: 1, EffectiveAtMS: time.Now().UnixMilli() - 10_000, EvidenceState: "ok"}).Error)
	service.InitHttpClient()
	return db
}

func qualityProviderRequest(t *testing.T, url string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, url)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, "test-upstream-key")
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 83)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "gpt-5")
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	info := &relaycommon.RelayInfo{
		Request:   &dto.GeneralOpenAIRequest{Model: "gpt-5", Messages: []dto.Message{{Role: "user", Content: "local"}}},
		RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta:    &relaycommon.ChannelMeta{ChannelId: 83, ChannelBaseUrl: url},
		RequestURLPath: "/v1/chat/completions", RequestId: "local",
		OriginModelName: "gpt-5", UsingGroup: "default",
		UserId: 81, TokenId: 82, TokenKey: "test",
		ForcePreConsume: true, StartTime: time.Now().Add(-time.Hour),
	}
	info.PriceData.ModelRatio = 1
	info.PriceData.CompletionRatio = 1
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
	info.UserSetting.BillingPreference = "wallet_only"
	return ctx, info
}

func qualityProviderMember(t *testing.T, info *relaycommon.RelayInfo) {
	t.Helper()
	if !model.MembershipEnabled() {
		t.Skip("requires KKAI_MEMBERSHIP_ENABLED=true")
	}
	catalog, err := model.PublishMembershipCatalog(model.MembershipCatalog{SalesEnabled: true, Tiers: []model.MembershipTier{{ID: "gold", Name: "Gold", Style: "gold", Rank: 1, Currency: "USD", PriceMinor: 100, Quota: 1000, Enabled: true, Discounts: map[string]float64{"default": 0.5}}}, Groups: []model.MembershipGroup{{Key: "default", Published: true, Enabled: true}}}, 0, 1)
	require.NoError(t, err)
	order, err := model.CreateMembershipOrder(model.MembershipOrderInput{UserID: 81, TierID: "gold", ReleaseID: catalog.ReleaseID, Provider: model.PaymentProviderEpay, PaymentMethod: "alipay", TradeNo: "fixture", ExpiresAt: common.GetTimestamp() + 300})
	require.NoError(t, err)
	_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{TradeNo: order.TradeNo, Provider: order.Provider, ReceiptID: "fixture", AmountMinor: order.AmountMinor, Currency: order.Currency, OneTime: true, Paid: true})
	require.NoError(t, err)
	info.MembershipPricing = &host.MembershipPricing{MaximumBeforeGroup: 100, QuotaPerUnit: common.QuotaPerUnit}
}

func qualityProviderAssert(t *testing.T, db *gorm.DB, key, source string, charge int64, notBefore int64, token bool) {
	t.Helper()
	var c model.QualityCharge
	require.NoError(t, db.Where("business_key=?", key).Take(&c).Error)
	require.Equal(t, "settled", c.State)
	require.Equal(t, "uid-default", c.GroupUID)
	require.Equal(t, source, c.Source)
	require.GreaterOrEqual(t, c.SentAtMS, notBefore)
	require.Equal(t, charge, c.ChargedQuota)
	require.NoError(t, model.CheckQualityChargeEvidence(db, c))
	balances := func(net int64) {
		var payer model.User
		var apiKey model.Token
		require.NoError(t, db.First(&payer, 81).Error)
		require.NoError(t, db.First(&apiKey, 82).Error)
		wallet, used := int64(1000000), int64(0)
		switch c.Source {
		case "wallet":
			wallet -= net
		case "subscription":
			var sub model.UserSubscription
			require.NoError(t, db.First(&sub, c.AccountID).Error)
			used = sub.AmountUsed
			require.Equal(t, net, used)
		case "membership":
			var member model.MembershipAccount
			require.NoError(t, db.First(&member, c.AccountID).Error)
			used = member.AmountUsed
			require.Equal(t, net, used)
		}
		require.Equal(t, wallet, payer.Quota)
		keyDebit := int64(0)
		if token {
			keyDebit = net
		}
		require.EqualValues(t, 1000-keyDebit, apiKey.RemainQuota)
		require.EqualValues(t, keyDebit, apiKey.UsedQuota)
		t.Logf("proof key=%s source=%s sent_ms=%d billed=%d net=%d wallet=%d entitlement_used=%d key_remaining=%d", key, c.Source, c.SentAtMS, charge, net, payer.Quota, used, apiKey.RemainQuota)
	}
	// The provider and transport use real local sockets and UTC clock.
	// Advance only the settlement worker, leaving the lease on wall time.
	end := max(c.SentAtMS+1, time.Now().UnixMilli())
	require.NoError(t, db.Create(&model.QualityEvent{EventID: "fixture", GroupUID: c.GroupUID, GroupKey: c.GroupKey, PolicyVersion: 1, StartProbeID: "red", EndProbeID: "green", StartAtMS: notBefore, EndAtMS: end, ConfirmedUntilMS: end, EvidenceState: "ok"}).Error)
	fence := model.MembershipRecoveryLeaderFence{Name: "local", Holder: "provider", Fence: 1}
	require.NoError(t, db.Create(&model.KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, Fence: fence.Fence, LeaseUntil: time.Now().Unix() + 90}).Error)
	day, err := time.ParseInLocation(time.DateOnly, model.QualityDay(c.SentAtMS), model.QualityZone)
	require.NoError(t, err)
	due := day.AddDate(0, 0, 1).Add(time.Hour).UnixMilli()
	require.NoError(t, model.RunQualitySettlement(t.Context(), fence, due-1))
	balances(charge)
	for range 2 {
		require.NoError(t, model.RunQualitySettlement(t.Context(), fence, due+1000))
		balances(0)
	}
	var notices []model.QualityNotification
	require.NoError(t, db.Find(&notices).Error)
	require.Len(t, notices, 1)
	require.Equal(t, charge, notices[0].CreditedQuota)
	require.Equal(t, 81, notices[0].UserID)
	t.Logf("proof key=%s notification_quota=%d count=%d", key, notices[0].CreditedQuota, len(notices))
	var credits int64
	require.NoError(t, db.Model(&model.QualityCredit{}).Count(&credits).Error)
	require.EqualValues(t, 1, credits)
}

func TestQualityProviderText(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reserve int
		source  string
		paid    int64
	}{
		{"wallet_equal", 30, "wallet", 30}, {"wallet_add", 10, "wallet", 30}, {"wallet_release", 40, "wallet", 30}, {"wallet_zero_reserve", 0, "wallet", 30}, {"subscription", 40, "subscription", 30}, {"membership", 40, "membership", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := qualityProviderLedger(t)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" {
					http.Error(w, "wrong route", 400)
					return
				}
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"fixture","object":"chat.completion","model":"gpt-5","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30}}`)
			}))
			defer upstream.Close()
			ctx, info := qualityProviderRequest(t, upstream.URL)
			key := "relay:local"
			switch tc.source {
			case "subscription":
				info.UserSetting.BillingPreference = "subscription_only"
				now := time.Now().Unix()
				require.NoError(t, db.Create(&model.SubscriptionPlan{Id: 455, Title: "Fixture", QuotaResetPeriod: model.SubscriptionResetNever}).Error)
				require.NoError(t, db.Create(&model.UserSubscription{Id: 22, UserId: 81, PlanId: 455, StartTime: now - 60, EndTime: now + 3*86400, AmountTotal: 1000, Status: "active"}).Error)
			case "membership":
				qualityProviderMember(t, info)
				key = "membership:local"
			}
			require.Nil(t, service.PreConsumeBilling(ctx, tc.reserve, info))
			before := time.Now().UnixMilli()
			require.Nil(t, TextHelper(ctx, info))
			require.EqualValues(t, 1, calls.Load())
			qualityProviderAssert(t, db, key, tc.source, tc.paid, before, true)
		})
	}
}

type qualityTaskSupplier struct {
	channel.TaskAdaptor
	url string
}

func (a qualityTaskSupplier) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.url + "/submit", nil
}
func (qualityTaskSupplier) BuildRequestHeader(_ *gin.Context, r *http.Request, _ *relaycommon.RelayInfo) error {
	r.Header.Set("Content-Type", "application/json")
	return nil
}

func TestQualityProviderDurable(t *testing.T) {
	for _, path := range []string{"task", "image"} {
		t.Run(path, func(t *testing.T) {
			db := qualityProviderLedger(t)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, "upstream-id")
			}))
			defer upstream.Close()
			ctx, info := qualityProviderRequest(t, upstream.URL)
			base := context.Background()
			const id = 3001
			before := time.Now().UnixMilli()
			switch path {
			case "task":
				task := &model.Task{ID: id, UserId: 81, Group: "default", TaskID: "task-fixture", ChannelId: 83, SubmitTime: time.Now().Unix()}
				require.NoError(t, db.Create(task).Error)
				require.Nil(t, service.PreConsumeTaskBilling(ctx, task, 40, info))
				_, ok, err := model.ClaimTaskSubmission(base, task.ID, nil)
				require.NoError(t, err)
				require.True(t, ok)
				response, err := channel.DoTaskApiRequest(qualityTaskSupplier{url: upstream.URL}, ctx, info, strings.NewReader("{}"))
				require.NoError(t, err)
				body, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				_, ok, err = model.PersistTaskSubmissionAcceptance(base, id, model.TaskSubmissionAcceptance{UpstreamTaskID: string(body), ChannelID: 83, Status: model.TaskStatusSuccess, TargetQuota: 30})
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, qualityCheckPending(db))
				_, err = model.AdjustTaskBilling(base, id, 30)
				require.NoError(t, err)
				for range 2 {
					require.NoError(t, model.CompleteTaskBillingRecovery(base, id))
				}
			case "image":
				require.NoError(t, db.Create(&model.KKAIImageGeneration{ID: id, UserID: 81, Model: "gpt-5", RequestedCount: 1, Status: model.ImageGenerationStatusSubmitting, BillingState: model.ImageGenerationBillingStatePending}).Error)
				require.NoError(t, service.SetImageStudioGenerationID(ctx, id))
				require.Nil(t, service.PreConsumeBilling(ctx, 40, info))
				require.NoError(t, service.MarkImageStudioGenerationDispatching(ctx))
				req, err := http.NewRequest(http.MethodPost, upstream.URL+"/images", strings.NewReader("{}"))
				require.NoError(t, err)
				response, err := channel.DoRequest(ctx, req, info)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				require.NoError(t, qualityCheckPending(db))
				require.NoError(t, model.PrepareImageGenerationAccounting(base, db, id, model.ImageGenerationAccountingPayload{
					TargetQuota: 30, OutputCount: 1, LogParams: model.RecordConsumeLogParams{ChannelId: 83, ModelName: "gpt-5", Quota: 30},
				}))
				for range 2 {
					require.NoError(t, service.SettleBilling(ctx, info, 30))
				}
			}
			require.EqualValues(t, 1, calls.Load())
			qualityProviderAssert(t, db, fmt.Sprintf("%s:%d", path, id), "wallet", 30, before, path == "task")
		})
	}
}

func qualityCheckPending(db *gorm.DB) error {
	var c model.QualityCharge
	if err := db.Take(&c).Error; err != nil {
		return err
	}
	if c.State != "awaiting_charge" || c.ChargedQuota != 0 || c.SentAtMS <= 0 {
		return fmt.Errorf("incorrect pending charge %s %d", c.State, c.ChargedQuota)
	}
	return nil
}

func TestQualityProviderPublicScope(t *testing.T) {
	db := qualityProviderLedger(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	require.NoError(t, db.Model(&model.QualityPolicy{}).Where("group_uid=?", "uid-default").Updates(map[string]any{
		"model": "gpt-5", "last_checked_at_ms": time.Now().UnixMilli(), "event_id": "prior", "gap_seconds": 420, "review_seconds": 900, "evidence_state": "ok",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-5", ChannelId: 83, Enabled: true}).Error)
	read := func() *service.GroupQuality {
		result, err := service.GetKKAIGroupStatuses(service.KKAIGroupStatusRequest{Window: "now", IncludeQuality: true, UsableGroups: map[string]string{"default": "Default"}})
		require.NoError(t, err)
		require.Len(t, result.Groups, 1)
		require.NotNil(t, result.Groups[0].Quality)
		return result.Groups[0].Quality
	}
	require.Equal(t, "covered", read().Mode)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-realtime", ChannelId: 84, Enabled: true}).Error)
	public := read()
	require.True(t, public.CoverageBlocked)
	require.Equal(t, "review", public.EvidenceState)
	require.Equal(t, "off", public.Mode)
	require.Equal(t, "prior", public.EventID)
	var original model.QualityPolicy
	require.NoError(t, db.Where("group_uid=?", "uid-default").Take(&original).Error)
	require.Equal(t, "covered", original.Mode)
	t.Logf("proof public_mode=%s blocked=%t evidence=%s preserved_policy=%s", public.Mode, public.CoverageBlocked, public.EvidenceState, original.Mode)
}

func TestQualityProviderNoCharge(t *testing.T) {
	for _, scenario := range []string{"zero", "release", "diagnostic"} {
		t.Run(scenario, func(t *testing.T) {
			db := qualityProviderLedger(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			ctx, info := qualityProviderRequest(t, server.URL)
			info.IsChannelTest = scenario == "diagnostic"
			if !info.IsChannelTest {
				require.Nil(t, service.PreConsumeBilling(ctx, 30, info))
			}
			req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("{}"))
			require.NoError(t, err)
			resp, err := channel.DoRequest(ctx, req, info)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.EqualValues(t, 1, calls.Load())
			switch scenario {
			case "zero":
				require.NoError(t, service.SettleBilling(ctx, info, 0))
			case "release":
				info.Billing.Refund(ctx)
				info.Billing.Refund(ctx)
			}
			var charges []model.QualityCharge
			require.NoError(t, db.Find(&charges).Error)
			if info.IsChannelTest {
				require.Empty(t, charges)
			} else {
				require.Len(t, charges, 1)
				require.Equal(t, "released", charges[0].State)
				require.Zero(t, charges[0].ChargedQuota)
			}
			var user model.User
			var token model.Token
			require.NoError(t, db.First(&user, 81).Error)
			require.NoError(t, db.First(&token, 82).Error)
			require.EqualValues(t, 1000000, user.Quota)
			require.EqualValues(t, 1000, token.RemainQuota)
			require.Zero(t, token.UsedQuota)
			var receipts int64
			require.NoError(t, db.Model(&model.QualityBillingReceipt{}).Count(&receipts).Error)
			require.Zero(t, receipts)
			t.Logf("proof %s wallet=%d key=%d receipts=%d", scenario, user.Quota, token.RemainQuota, receipts)
		})
	}
}

package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeTwoTurnsSettleOnlyOnce(t *testing.T) {
	if model.MembershipEnabled() {
		t.Skip("ordinary wallet and subscription")
	}
	t.Setenv("KKAI_QUALITY_ENABLED", "0")
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	previous := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"ws-billing":1}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previous)) })
	for _, tc := range []struct {
		name                                  string
		subscription, quality, tiered, policy bool
		replay, anonymous, vad                bool
	}{
		{name: "wallet"},
		{name: "subscription", subscription: true},
		{name: "wallet_replayed_terminal", replay: true},
		{name: "wallet_anonymous_replay", anonymous: true, replay: true},
		{name: "subscription_anonymous_replay", anonymous: true, replay: true, subscription: true},
		{name: "wallet_anonymous_vad", anonymous: true, vad: true},
		{name: "wallet_with_later_policy_error", policy: true},
		{name: "quality_wallet", quality: true},
		{name: "tiered_wallet", tiered: true},
		{name: "quality_wallet_policy", quality: true, policy: true},
		{name: "quality_subscription_policy", quality: true, subscription: true, policy: true},
		{name: "quality_tiered_wallet_policy", quality: true, tiered: true, policy: true},
		{name: "quality_tiered_subscription_policy", quality: true, tiered: true, policy: true, subscription: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(ws *websocket.Conn, _ *http.Request) {
				for i := 1; i <= 2; i++ {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
					if tc.vad && !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.speech_stopped"}`))) {
						return
					}
					id := ""
					if !tc.anonymous {
						id = fmt.Sprintf(`"id":"turn-%d",`, i)
					}
					frame := `{"type":"response.done","response":{` + id + `"usage":{"total_tokens":100,"input_tokens":100,"input_token_details":{"text_tokens":100}}}}`
					if i == 2 && tc.replay {
						// A named replay belongs to the first response. For an
						// anonymous replay there is no third request or VAD turn.
						duplicate := strings.Replace(frame, "turn-2", "turn-1", 1)
						duplicate = strings.Replace(duplicate, `"type":`, `"event_id":"replay","type":`, 1)
						if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(duplicate))) {
							return
						}
					}
					if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(frame))) {
						return
					}
				}
				if tc.policy {
					if _, _, err := ws.ReadMessage(); err == nil {
						// The rejected turn produced only an estimate, not a
						// completion. It cannot increase the first two turns' bill.
						assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"conversation.item.created","item":{"type":"message","content":[{"type":"input_text","text":"rejected turn"}]}}`)))
						assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","error":{"code":"cyber_policy","message":"rejected"}}`)))
					}
					return
				}
				assert.NoError(t, ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
			})
			f.closeAndWait(t)
			if !tc.tiered {
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{}`}))
			}
			if tc.quality {
				t.Setenv("KKAI_QUALITY_ENABLED", "1")
				t.Setenv("KKAI_QUALITY_MODEL_ALIASES", `{"ws-billing":true}`)
				require.NoError(t, model.DB.AutoMigrate(model.QualityModels()...))
				require.NoError(t, model.DB.Create(&model.QualitySettings{SettlementTime: "01:00", Version: 1}).Error)
				require.NoError(t, model.DB.Create(&model.QualityPolicy{GroupUID: "test", GroupKey: "default", Mode: "covered"}).Error)
				require.NoError(t, model.InitQuality(model.DB))
				t.Cleanup(func() {
					t.Setenv("KKAI_QUALITY_ENABLED", "0")
					require.NoError(t, model.InitQuality(nil))
				})
			}
			var sub model.UserSubscription
			if tc.subscription {
				// Subscription caches outlive the per-case Redis client.
				common.RedisEnabled = false
				require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
				plan := model.SubscriptionPlan{Title: "Realtime", DurationUnit: model.SubscriptionDurationDay, DurationValue: 1, TotalAmount: 1000, QuotaResetPeriod: model.SubscriptionResetNever, Enabled: true}
				require.NoError(t, model.DB.Create(&plan).Error)
				now := model.GetDBTimestamp()
				sub = model.UserSubscription{UserId: f.user.Id, PlanId: plan.Id, AmountTotal: plan.TotalAmount, Status: "active", StartTime: now, EndTime: now + 3600}
				require.NoError(t, model.DB.Create(&sub).Error)
				require.NoError(t, model.DB.Model(f.user).Update("setting", `{"billing_preference":"subscription_only"}`).Error)
				require.NoError(t, model.InvalidateUserCache(f.user.Id))
				t.Cleanup(func() { require.NoError(t, model.PurgeSubscriptionPlanCache()) })
			}
			client, done := dialRealtimeForDrain(t, f.token)
			for turn := 1; turn <= 2; turn++ {
				if tc.vad {
					require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.append","audio":"AAAA"}`)))
					require.Equal(t, "input_audio_buffer.speech_stopped", readResponsesWSTestEvent(t, client)["type"])
				} else {
					require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","response":{}}`)))
				}
				event := readResponsesWSTestEvent(t, client)
				require.Equal(t, "response.done", event["type"])
				if !tc.anonymous {
					require.Equal(t, fmt.Sprintf("turn-%d", turn), event["response"].(map[string]any)["id"])
				}
				if turn == 1 {
					// The next create has not been sent yet. The first turn must
					// already be covered, without waiting for socket closure.
					var token model.Token
					require.NoError(t, model.DB.First(&token, f.token.Id).Error)
					if tc.quality && !tc.tiered {
						var parent model.QualityCharge
						require.NoError(t, model.DB.Where("business_key LIKE ?", "relay:%").Take(&parent).Error)
						assert.EqualValues(t, 2900, int64(token.RemainQuota)+parent.ReservedQuota)
					} else {
						assert.EqualValues(t, 2900, token.RemainQuota)
					}
				}
			}
			if tc.policy {
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","response":{}}`)))
				require.Equal(t, "conversation.item.created", readResponsesWSTestEvent(t, client)["type"])
			}
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("realtime handler did not settle on upstream close")
			}
			if tc.quality {
				var parent model.QualityCharge
				require.NoError(t, model.DB.Where("business_key LIKE ?", "relay:%").Take(&parent).Error)
				var turns []model.QualityCharge
				require.NoError(t, model.DB.Where("business_key LIKE ?", "realtime:%").Find(&turns).Error)
				if tc.tiered {
					assert.Empty(t, turns)
					assert.EqualValues(t, 200, parent.ChargedQuota)
					assert.Equal(t, "ambiguous_dispatch", parent.ReviewReason)
				} else {
					require.Len(t, turns, 2)
					assert.EqualValues(t, 200, turns[0].ChargedQuota+turns[1].ChargedQuota)
					assert.Zero(t, parent.ChargedQuota)
				}
			}
			var user model.User
			var token model.Token
			var channel model.Channel
			require.NoError(t, model.DB.First(&user, f.user.Id).Error)
			require.NoError(t, model.DB.First(&token, f.token.Id).Error)
			require.NoError(t, model.DB.First(&channel, f.channel.Id).Error)
			if tc.subscription {
				require.NoError(t, model.DB.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 200, sub.AmountUsed)
				assert.EqualValues(t, 100000, user.Quota)
			} else {
				assert.EqualValues(t, 99800, user.Quota)
			}
			assert.EqualValues(t, 2800, token.RemainQuota)
			assert.EqualValues(t, 200, token.UsedQuota)
			assert.EqualValues(t, 200, user.UsedQuota)
			assert.EqualValues(t, 200, channel.UsedQuota)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.EqualValues(t, 200, logs[0].Quota)
		})
	}
}

package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityReceiptRoutes(t *testing.T) {
	old, logs, secure := model.DB, model.LOG_DB, common.SessionCookieSecure
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.SessionCookieSecure = old, logs, secure
		require.NoError(t, model.InitQuality(old))
	})
	t.Setenv("KKAI_QUALITY_ENABLED", "0")
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}, &model.Tenant{}, &model.TenantDomain{}, &model.TenantMembership{}))
	require.NoError(t, db.AutoMigrate(&model.MembershipAccount{}, &model.UserSubscription{}))
	require.NoError(t, db.Create(&model.Tenant{ID: 42, Status: model.TenantStatusActive}).Error)
	require.NoError(t, db.Create(&model.TenantDomain{TenantID: 42, Hostname: "tenant.test", Status: model.TenantDomainStatusActive}).Error)
	r := gin.New()
	r.Use(middleware.TenantContext(db, "quality.test"), middleware.TenantFeatureGate())
	registerQualityRoutes(r.Group("/api"))
	const site = "https://quality.test"
	send := func(host, path, auth, body, origin string) *httptest.ResponseRecorder {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPut
		}
		req := httptest.NewRequest(method, host+"/api/quality/self/"+path, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	get := func(path, auth string) *httptest.ResponseRecorder { return send(site, path, auth, "", site) }
	session := func(id, role int, name string, tenant int64) string {
		require.NoError(t, db.Create(&model.User{Id: id, Username: name, AffCode: name, Status: common.UserStatusEnabled, Role: role, Group: "default", TenantID: tenant}).Error)
		if tenant != 0 {
			require.NoError(t, db.Create(&model.TenantMembership{TenantID: tenant, UserID: id, Role: model.TenantMembershipRoleCustomer, Status: model.TenantMembershipStatusActive}).Error)
		}
		s, err := service.CreateLoginSession(id, "test", "127.0.0.1", "quality")
		require.NoError(t, err)
		return s.AccessToken
	}
	owner := session(801, common.RoleCommonUser, "alice", 0)
	other := session(802, common.RoleRootUser, "bob", 0)
	tenant := session(803, common.RoleCommonUser, "tenant", 42)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	token := model.AccessTokenPrefix + suffix
	grant := model.UserAccessToken{Name: "read", TokenHash: model.AccessTokenFingerprint(token), TokenHint: model.AccessTokenHint(token)}
	require.NoError(t, grant.SetScopes([]string{"usage:read"}))
	require.NoError(t, model.CreateUserAccessToken(801, &grant, service.AccessTokenMaxPerUser))
	const ledger = "credits?destination=wallet"
	for _, path := range []string{"overview", ledger} {
		assert.Equal(t, 401, get(path, "").Code)
		assert.Equal(t, 403, get(path, token).Code)
		assert.Equal(t, 403, send("https://tenant.test", path, tenant, "", "https://tenant.test").Code)
		assert.Equal(t, 503, get(path, owner).Code)
	}
	require.NoError(t, kkaimigrate.ApplyQualityV2Expansion(t.Context(), db, kkaimigrate.Options{Offline: true}))
	t.Setenv("KKAI_QUALITY_ENABLED", "1")
	require.NoError(t, model.InitQuality(db))

	const notice = "credits?notification_id=note&delivery_day=2026-12-31&expected_revision=9007199254740993"
	for _, path := range []string{
		"overview?tenant_id=1", "overview?p=1", "overview?%GG", "credits", "credits?day=2026-12-31",
		"credits?delivery_day=2026-12-31", "credits?notification_id=note&expected_revision=1",
		"credits?notification_id=note&delivery_day=2026-12-31", "credits?destination=token",
		notice + "&destination=wallet", notice + "&p=1&p=2", strings.Replace(notice, "note", strings.Repeat("x", 41), 1),
		strings.Replace(notice, "note", "private%2Fname", 1), strings.Replace(notice, "9007199254740993", "9223372036854775808", 1),
		ledger + "&from_day=2026-12-15", ledger + "&from_day=2026-12-31&to_day=2026-12-01",
		ledger + "&from_day=2026-11-30&to_day=2026-12-31", ledger + "&delivery_day=2026-02-29", ledger + "&delivery_day=",
		ledger + "&delivery_day=2026-12-31&from_day=2026-12-01&to_day=2026-12-31",
		ledger + "&p=-1", ledger + "&p=0", ledger + "&page_size=101", ledger + "&p=1000001",
		ledger + "&p=%GG", ledger + "&user_id=802", ledger + "&destination=wallet", ledger + "&ps=10",
	} {
		w := get(path, owner)
		assert.Equal(t, 400, w.Code, path)
		assert.Contains(t, w.Body.String(), "INVALID_REQUEST", path)
	}
	w := get(ledger+"&from_day=2026-12-01&to_day=2026-12-31&p=1000000&page_size=100", owner)
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"success":true,"message":"","data":{"page":1000000,"page_size":100,"total":0,"items":[]}}`, w.Body.String())

	for _, row := range []any{
		&model.Token{Id: 7, UserId: 801, Key: "synthetic", RemainQuota: 111},
		&model.MembershipAccount{ID: 8, UserID: 801, AmountTotal: 400, AmountUsed: 200},
		&model.UserSubscription{Id: 9, UserId: 801, AmountTotal: 500, AmountUsed: 300},
		&model.QualityNotification{ID: "note", UserID: 801, Revision: 9007199254740993, DeliveryDay: "2026-12-31", CreditedQuota: 1},
		&model.QualityCharge{ChargeID: "one", BusinessKey: "relay:one", RequestID: "request", Model: "gpt-5", Source: "wallet", GroupKey: "hidden", GroupUID: "private", GPT: true, UserID: 801, State: "settled", SentAtMS: 1798625948000, ChargedQuota: 1, RefundedQuota: 1},
		&model.QualityRefundItem{ChargeID: "one", ItemID: "item", UserID: 801, State: "credited", Day: "2026-12-30", StatementID: "statement", BatchID: "batch", SentAtMS: 1798625948000, EventID: "private-event"},
		&model.QualityStatement{StatementID: "statement", UserID: 801, Day: "2026-12-30", State: "credited"},
		&model.QualityBatch{BatchID: "batch", Day: "2026-12-30", DeliveryDay: "2026-12-31", RefundedQuota: 5678},
		&model.QualityCredit{CreditID: "credit", ItemID: "item", ChargeID: "one", BatchID: "batch", UserID: 801, Destination: "wallet", AllocationKey: "private-key", Quota: 1, CreditedAtMS: 1798650201000},
		&model.QualityOutbox{ChargeID: "one", UserID: 801, StatementID: "statement", DeliveryDay: "2026-12-31", NotificationID: "note", Quota: 1},
	} {
		require.NoError(t, db.Create(row).Error)
	}
	type ledgerSnapshot struct {
		Wallet        int
		Tokens        []model.Token
		Memberships   []model.MembershipAccount
		Subscriptions []model.UserSubscription
		Charges       []model.QualityCharge
		Items         []model.QualityRefundItem
		Statements    []model.QualityStatement
		Batches       []model.QualityBatch
		Credits       []model.QualityCredit
		Outbox        []model.QualityOutbox
		Notices       []model.QualityNotification
	}
	snapshot := func() ledgerSnapshot {
		var s ledgerSnapshot
		require.NoError(t, db.Model(&model.User{}).Select("quota").Where("id=801").Scan(&s.Wallet).Error)
		for _, dest := range []any{&s.Tokens, &s.Memberships, &s.Subscriptions, &s.Charges, &s.Items, &s.Statements, &s.Batches, &s.Credits, &s.Outbox, &s.Notices} {
			require.NoError(t, db.Find(dest).Error)
		}
		return s
	}
	baseline := snapshot()
	require.Len(t, baseline.Notices, 1)
	for _, path := range []string{"overview", notice, ledger + "&delivery_day=2026-12-31", "charges/one", "statements/statement", "notifications"} {
		w := get(path, owner)
		require.Equal(t, 200, w.Code, w.Body.String())
		assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
		assert.Contains(t, w.Header().Get("Cache-Control"), "private")
		assert.NotContains(t, w.Body.String(), "hidden")
		assert.NotContains(t, w.Body.String(), "private")
		assert.NotContains(t, w.Body.String(), `"credited_quota":"5678"`)
	}
	assert.Contains(t, get("overview", owner).Body.String(), `"revision":"9007199254740993"`)
	assert.Contains(t, get(notice, owner).Body.String(), `"quota":"1"`)
	assert.Contains(t, get("overview", other).Body.String(), `"credited_count":0`)
	assert.Contains(t, get(ledger+"&delivery_day=2026-12-31", other).Body.String(), `"items":[]`)
	for _, path := range []string{notice, "charges/one", "statements/statement"} {
		w := get(path, other)
		assert.Equal(t, 404, w.Code, path)
		assert.JSONEq(t, `{"success":false,"message":"NOT_FOUND","code":"NOT_FOUND"}`, w.Body.String())
	}
	assert.Equal(t, 404, get(strings.Replace(notice, "12-31", "12-30", 1), owner).Code)
	w = get(strings.Replace(notice, "9007199254740993", "1", 1), owner)
	assert.Equal(t, 409, w.Code)
	assert.JSONEq(t, `{"success":false,"message":"VERSION_CONFLICT","code":"VERSION_CONFLICT"}`, w.Body.String())

	common.SessionCookieSecure = true
	const read = "notifications/note/read"
	const body = `{"expected_revision":"9007199254740993"}`
	assert.Equal(t, 403, send(site, read, owner, body, "https://other.test").Code)
	assert.Equal(t, 404, send(site, read, other, body, site).Code)
	assert.Equal(t, 409, send(site, read, owner, `{"expected_revision":"1"}`, site).Code)
	before := get("overview", owner)
	require.Equal(t, http.StatusOK, before.Code)
	assert.Contains(t, before.Body.String(), `"unread_count":1`)
	assert.Contains(t, before.Body.String(), `"read_revision":"0"`)
	previous := get(notice, owner)
	require.Equal(t, http.StatusOK, previous.Code)
	assert.Equal(t, baseline, snapshot())
	for range 2 {
		w = send(site, read, owner, body, site)
		require.Equal(t, 200, w.Code, w.Body.String())
		assert.JSONEq(t, `{"success":true,"message":"","data":true}`, w.Body.String())
	}
	after := get("overview", owner)
	require.Equal(t, http.StatusOK, after.Code)
	assert.Contains(t, after.Body.String(), `"receipt":null`)
	assert.Contains(t, after.Body.String(), `"unread_count":0`)
	assert.Contains(t, after.Body.String(), `"credited_quota":"1"`)
	assert.Contains(t, get("notifications", owner).Body.String(), `"read_revision":"9007199254740993"`)
	assert.JSONEq(t, previous.Body.String(), get(notice, owner).Body.String())
	baseline.Notices[0].ReadRevision = 9007199254740993
	assert.Equal(t, baseline, snapshot())

	require.NoError(t, db.Model(&model.QualityCredit{}).Where("charge_id=?", "one").UpdateColumn("quota", 2).Error)
	for _, path := range []string{notice, ledger + "&delivery_day=2026-12-31", "overview"} {
		w := get(path, owner)
		assert.Equal(t, 503, w.Code)
		assert.JSONEq(t, `{"success":false,"code":"QUALITY_UNAVAILABLE","message":"QUALITY_UNAVAILABLE"}`, w.Body.String())
	}
	require.NoError(t, db.Delete(&model.QualitySettings{}, "tenant_id=0").Error)
	assert.Equal(t, 503, get("overview", other).Code)
}

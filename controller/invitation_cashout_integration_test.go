//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Pair with the isolated Invitations local_gateway_fixture. The address and
// credentials are intentionally fixed to synthetic, loopback-only fixtures.
func TestInvitationCashoutLocalLedger(t *testing.T) {
	if os.Getenv("KKAI_CASHOUT_LOCAL_FIXTURE") != "1" {
		t.Skip("requires Invitations local_gateway_fixture")
	}
	t.Setenv("INVITATION_CASHOUT_URL", "http://127.0.0.1:53101/invitations/api/internal/cashouts")
	t.Setenv("INVITATION_CASHOUT_SECRET_FILE", "")
	t.Setenv("INVITATION_CASHOUT_SECRET", "cashout-local-fixture-never-used-outside-tests")
	t.Setenv("INVITATION_CASHOUT_WECHAT_ACCOUNT", "fixture-account")
	t.Setenv("INVITATION_CASHOUT_ALIPAY_ACCOUNT", "fixture-account-2")
	t.Setenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS", "30")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("KKAI_CASHOUT_ASSET_DIR", dir)
	t.Setenv("KKAI_CASHOUT_ASSET_KEY_ID", "test1")
	t.Setenv("KKAI_CASHOUT_ASSET_KEYS_FILE", "")
	t.Setenv("KKAI_CASHOUT_ASSET_KEYS", "test1:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	db := walletCallbackDB(t)
	oldLog, oldDialect := model.LOG_DB, common.MainDatabaseType()
	model.LOG_DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { model.LOG_DB = oldLog; common.SetMainDatabaseType(oldDialect) })
	require.NoError(t, kkaimigrate.ApplyCashoutExpansion(t.Context(), db, kkaimigrate.Options{Offline: true}))
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.AuditLog{}))
	for _, field := range []string{"UserID", "DeletedAt"} {
		if !db.Migrator().HasColumn(&model.PasskeyCredential{}, field) {
			require.NoError(t, db.Migrator().AddColumn(&model.PasskeyCredential{}, field))
		}
	}
	service.RefreshRuntimeReadSchemas(t.Context(), db)
	require.True(t, service.CashoutReadSchemaReady(t.Context(), db))
	require.NoError(t, db.Create(&model.User{Id: 44, Username: "testpayer", Password: "fixture-only", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}).Error)
	require.NoError(t, db.Create(&model.UserSession{SID: "cashout-test-44", UserID: 44, Status: model.UserSessionStatusActive, UserAuthVersion: 1, Version: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()}).Error)
	for i, amount := range []int64{10000, 9800} {
		id := 901 + i
		o := model.TopUp{Id: id, UserId: 12, TradeNo: fmt.Sprintf("tx-%d", id), Status: common.TopUpStatusSuccess,
			CreateTime: 1699999900, CompleteTime: 1700000000, WalletLifecycleVersion: 1, Currency: "CNY", CurrencyExponent: 2,
			PaidMinor: amount, PayableMinor: &amount, CreditedQuota: int64(51000000 - i*1000000), PaymentProvider: model.PaymentProviderEpay, ProviderPaymentState: "paid", ProviderAccountRef: "fixture", ProviderEnvironment: "sandbox", PricingMode: "fixed"}
		paid := model.WalletPaymentReceipt{ID: int64(21 + i), TopUpID: &id, PaidAt: o.CompleteTime, AmountMinor: amount, Provider: o.PaymentProvider, ProviderAccountRef: o.ProviderAccountRef, ProviderEnvironment: o.ProviderEnvironment, TransactionID: o.TradeNo, Currency: "CNY", CurrencyExponent: 2, VerificationStatus: "verified", PricingVerified: true, ProcessingStatus: "credited", EvidenceRef: o.TradeNo}
		paid.ReceiptKey = model.WalletPaymentReceiptKey(paid.Provider, paid.ProviderAccountRef, paid.ProviderEnvironment, paid.TransactionID)
		require.NoError(t, db.Create(&o).Error)
		require.NoError(t, db.Create(&paid).Error)
	}
	const owner, reviewer, payer = 11, 33, 44
	var id, proof string
	var seq int
	send := func(actor int, action string, in gin.H, file []byte, want int) *httptest.ResponseRecorder {
		t.Helper()
		admin := actor == reviewer || actor == payer
		method, path := "GET", "/"+action
		handler := CashoutRead(admin, action)
		var b bytes.Buffer
		mime := "application/json"
		if in != nil {
			method = "POST"
			handler = CashoutWrite(admin, action)
			if file != nil {
				form := multipart.NewWriter(&b)
				for k, v := range in {
					require.NoError(t, form.WriteField(k, fmt.Sprint(v)))
				}
				part, e := form.CreateFormFile("file", "synthetic.png")
				require.NoError(t, e)
				_, e = part.Write(file)
				require.NoError(t, e)
				require.NoError(t, form.Close())
				mime = form.FormDataContentType()
			} else {
				raw, e := common.Marshal(in)
				require.NoError(t, e)
				b.Write(raw)
			}
		} else if action == "collection-image" || action == "user-receipt-image" || action == "redactions-image" || action == "proofs-image" {
			handler = CashoutImage(admin, action[:len(action)-6])
			path += "/image"
		}
		c, r := cashoutTestContext(actor, admin, method, path, id, b.Bytes())
		c.Request.Header.Set("Content-Type", mime)
		seq++
		c.Request.Header.Set("Idempotency-Key", fmt.Sprintf("fixture-%d", seq))
		c.Request.Header.Set("X-Security-Proof", proof)
		handler(c)
		require.Equal(t, want, r.Code, "%s %s %s", method, action, r.Body.String())
		assert.Contains(t, r.Header().Get("Cache-Control"), "no-store")
		return r
	}
	data := func(r *httptest.ResponseRecorder) gin.H {
		t.Helper()
		var reply struct {
			Success bool
			Data    gin.H
		}
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &reply))
		require.True(t, reply.Success, r.Body.String())
		return reply.Data
	}
	read := func(actor int, action string) gin.H { t.Helper(); return data(send(actor, action, nil, nil, 200)) }
	post := func(actor int, action string, in gin.H) gin.H {
		t.Helper()
		return data(send(actor, action, in, nil, 200))
	}
	verify := func(action string, detail gin.H) string {
		t.Helper()
		raw, e := common.Marshal(gin.H{"action": action, "digest": detail["verificationDigest"]})
		require.NoError(t, e)
		binding, e := service.BindVerificationOperation(service.VerificationOperation{Scope: service.VerificationScopeAdminInvitationCashout, Context: raw})
		require.NoError(t, e)
		issued, e := service.CompleteSecurityVerification(service.AuthIdentity{UserID: payer, SessionID: "cashout-test-44", UserAuthVersion: 1, SessionVersion: 1}, binding, service.VerificationMethodPassword)
		require.NoError(t, e)
		return issued.ProofToken
	}

	// An explicit resolution fences a delayed command, without changing an
	// already committed result or handing out a fresh collection grant.
	resolve := func(key string) gin.H {
		t.Helper()
		c, r := cashoutTestContext(owner, false, "POST", "/operations/"+key+"/resolve", "", []byte("{}"))
		c.Params = gin.Params{{Key: "operation", Value: key}}
		c.Request.Header.Set("Idempotency-Key", key)
		CashoutWrite(false, "resolve-operation")(c)
		require.Equal(t, 200, r.Code, r.Body.String())
		return data(r)
	}
	assert.Equal(t, "failed", resolve("never-sent")["state"])
	caps := read(owner, "capabilities")
	require.Equal(t, true, caps["canApply"], "%v", caps)
	q := post(owner, "quotes", gin.H{})
	require.EqualValues(t, 990, q["cashMinor"])
	require.EqualValues(t, 2, q["recordCount"])
	channel, recipient := "wechat", "wxp://f2f0EXAMPLE_CODE_11111"
	if os.Getenv("KKAI_CASHOUT_LOCAL_CHANNEL") == "alipay" {
		channel, recipient = "alipay", "https://qr.alipay.com/fkx123456789012"
	}
	qr, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(recipient, gozxing.BarcodeFormat_QR_CODE, 240, 240)
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, qr))
	fields := gin.H{"quoteId": q["quoteId"], "quoteVersion": 1, "noticeVersion": caps["noticeVersion"], "channel": channel, "payeeName": "林示例", "consent": true}
	profile := data(send(owner, "collection-profiles", fields, buf.Bytes(), 200))
	assert.Equal(t, "林*", profile["payeeNameMasked"])
	create := gin.H{"quoteId": q["quoteId"], "quoteVersion": 1, "profileId": profile["profileId"], "profileVersion": 1, "channel": channel, "policyVersion": q["policyVersion"]}
	order := post(owner, "create", create)
	resolved := resolve(fmt.Sprintf("fixture-%d", seq))
	require.Equal(t, "succeeded", resolved["state"])
	assert.Equal(t, order["cashoutId"], resolved["result"].(map[string]any)["cashoutId"])
	require.Equal(t, "pending_review", order["cashStatus"])
	id = order["cashoutId"].(string)
	send(12, "detail", nil, nil, 404)
	assert.EqualValues(t, 1, read(reviewer, "list")["pendingCount"])
	inbox := read(reviewer, "notifications")
	require.EqualValues(t, 1, inbox["unread"])
	notice := inbox["items"].([]any)[0].(map[string]any)
	assert.Equal(t, "create", notice["action"])
	post(reviewer, "notifications-read", gin.H{"eventId": notice["eventId"]})
	assert.EqualValues(t, 0, read(reviewer, "notifications")["unread"])
	post(reviewer, "approve", gin.H{"expectedVersion": 1})
	send(reviewer, "claim", gin.H{"expectedVersion": 2}, nil, 403)
	send(payer, "claim", gin.H{"expectedVersion": 2}, nil, 403)
	proof = verify("claim", read(payer, "detail"))
	claim := post(payer, "claim", gin.H{"expectedVersion": 2})
	attempt := claim["attemptId"]
	require.NotEmpty(t, attempt)
	assert.Equal(t, "林示例", read(payer, "collection")["payeeName"])
	send(payer, "collection-image", nil, nil, 200)
	send(payer, "collection-image", nil, nil, 403)
	post(payer, "report-paid", gin.H{"expectedVersion": 3, "attemptId": attempt})
	send(payer, "receipt", gin.H{"expectedVersion": 4, "attemptId": attempt}, nil, 403)
	send(payer, "collection", nil, nil, 403)
	img := image.NewRGBA(image.Rect(0, 0, 180, 120))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	buf.Reset()
	require.NoError(t, png.Encode(&buf, img))
	data(send(payer, "proofs", gin.H{"expectedVersion": 4, "attemptId": attempt}, buf.Bytes(), 200))
	d := read(payer, "detail")
	require.NotEmpty(t, d["proofId"])
	post(payer, "receipt", gin.H{"expectedVersion": 5, "attemptId": attempt, "proofId": d["proofId"], "proofVersion": 1, "paidAt": time.Now().UTC().Format(time.RFC3339), "paidMinor": 990, "accountConfirmed": true, "transactionId": "00001234", "receiptNo": "internal-only"})
	post(payer, "redactions", gin.H{"expectedVersion": 6, "attemptId": attempt, "proofVersion": 1, "receiptVersion": 1, "rects": []service.CashoutRect{{X: 0.1, Y: 0.1, Width: 0.2, Height: 0.2}}})
	settle := gin.H{"expectedVersion": 7, "attemptId": attempt, "receiptVersion": 1, "proofVersion": 1, "copyVersion": 1, "privacyReviewed": true}
	send(payer, "settle", settle, nil, 409)
	preview := send(payer, "redactions-image", nil, nil, 200)
	settle["previewToken"] = preview.Header().Get("X-Cashout-Preview")
	require.NotEmpty(t, settle["previewToken"])
	proof = verify("settle", read(payer, "detail"))
	post(payer, "settle", settle)
	send(payer, "proofs-image", nil, nil, 403)
	send(12, "user-receipt", nil, nil, 404)
	receipt := read(owner, "user-receipt")
	assert.Equal(t, "00001234", receipt["transactionId"])
	assert.NotContains(t, receipt, "receiptNo")
	assert.NotContains(t, receipt, "account")
	assert.Equal(t, preview.Body.Bytes(), send(owner, "user-receipt-image", nil, nil, 200).Body.Bytes())
	post(reviewer, "withhold", gin.H{"expectedVersion": 8, "attemptId": attempt, "copyVersion": 1, "reason": "privacy review"})
	send(owner, "user-receipt-image", nil, nil, 404)
	assert.Equal(t, "withheld", read(owner, "user-receipt")["receiptImageState"])
	feedback := gin.H{"expectedVersion": 9, "reasonCode": "not_received"}
	ticket := post(owner, "feedback", feedback)
	assert.NotEmpty(t, ticket["ticketId"])
	assert.Equal(t, ticket, post(owner, "feedback", feedback))
	assert.Equal(t, ticket, read(owner, "feedback"))
	assert.Equal(t, "paid", read(owner, "detail")["cashStatus"])
	archived := read(payer, "detail")
	assert.NotEmpty(t, archived["proofId"])
	assert.NotContains(t, archived, "account")
	assert.NotContains(t, archived, "receiptNo")
	access := post(payer, "audit-access", gin.H{"expectedVersion": 10, "attemptId": attempt, "reason": "review withheld receipt"})
	require.NotEmpty(t, access["token"])
	send(payer, "redactions", gin.H{"expectedVersion": 10, "attemptId": attempt, "proofVersion": 1, "receiptVersion": 1}, nil, 403)
	post(payer, "redactions", gin.H{"expectedVersion": 10, "auditToken": access["token"], "attemptId": attempt, "proofVersion": 1, "receiptVersion": 1, "rects": []service.CashoutRect{{X: 0.1, Y: 0.1, Width: 0.4, Height: 0.3}}})
	revised := send(payer, "redactions-image", nil, nil, 200)
	assert.NotEqual(t, preview.Body.Bytes(), revised.Body.Bytes())
	proof = verify("republish", read(payer, "detail"))
	post(payer, "republish", gin.H{"expectedVersion": 11, "attemptId": attempt, "proofVersion": 1, "receiptVersion": 1, "copyVersion": 2, "privacyReviewed": true, "previewToken": revised.Header().Get("X-Cashout-Preview"), "reason": "rechecked"})
	assert.Equal(t, revised.Body.Bytes(), send(owner, "user-receipt-image", nil, nil, 200).Body.Bytes())
	t.Setenv("WALLET_REFUND_INVITATIONS_URL", "http://127.0.0.1:53101/invitations/api/internal/refund-rebates")
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET_FILE", "")
	t.Setenv("WALLET_REFUND_INVITATIONS_SECRET", "wallet-refund-local-fixture-never-used-outside-tests")
	disposition, err := service.WalletRefundInvitation(t.Context(), "preview", "", service.WalletRefundInvitationRequest{TopUpID: 901, UserID: 12})
	require.NoError(t, err)
	assert.Equal(t, "cash", disposition.Kind)
	assert.Zero(t, disposition.EligibleQuota)
	assert.Equal(t, "finance_followup", disposition.Reason)
}

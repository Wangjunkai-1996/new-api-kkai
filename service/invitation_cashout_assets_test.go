//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cashoutTestAssets(t *testing.T) *CashoutAssets {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("KKAI_CASHOUT_ASSET_DIR", dir)
	t.Setenv("KKAI_CASHOUT_ASSET_KEY_ID", "test1")
	t.Setenv("KKAI_CASHOUT_ASSET_KEYS_FILE", "")
	t.Setenv("KKAI_CASHOUT_ASSET_KEYS", "test1:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	store, err := NewCashoutAssets()
	require.NoError(t, err)
	return store
}

func cashoutQRFixture(t *testing.T, payloads ...string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, len(payloads)*240, 240))
	for i, payload := range payloads {
		code, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(payload, gozxing.BarcodeFormat_QR_CODE, 240, 240)
		require.NoError(t, err)
		draw.Draw(img, image.Rect(i*240, 0, (i+1)*240, 240), code, image.Point{}, draw.Src)
	}
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, img))
	return out.Bytes()
}

func TestCashoutAssetsProfileIsolationAndCleanup(t *testing.T) {
	store := cashoutTestAssets(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	qr := cashoutQRFixture(t, "wxp://f2f0EXAMPLE_CODE_11111")
	save := func(key, name string) (CashoutAsset, error) {
		return store.SaveProfile(ctx, 71, key, "quote-100", 3, "wechat", name, "notice.1", bytes.NewReader(qr))
	}
	profile, err := save("create", "示例用户")
	require.NoError(t, err)
	assert.Empty(t, profile.Name)
	assert.Empty(t, profile.Bytes)
	assert.Equal(t, "示*", profile.MaskedName)
	assert.True(t, profile.ExpiresAt.After(now))
	_, err = store.Read(ctx, profile.ID, CashoutCollectionQR, "", "", 71)
	require.ErrorIs(t, err, ErrCashoutAssetNotFound)
	for _, c := range []struct {
		id      int
		quote   string
		version int64
		channel string
	}{{72, "quote-100", 3, "wechat"}, {71, "another", 3, "wechat"}, {71, "quote-100", 4, "wechat"}, {71, "quote-100", 3, "alipay"}} {
		_, err = store.PinProfile(ctx, c.id, profile.ID, c.quote, c.version, c.channel, "place")
		assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	}
	pinned, err := store.PinProfile(ctx, 71, profile.ID, "quote-100", 3, "wechat", "place")
	require.NoError(t, err)
	assert.Equal(t, profile.ID, pinned.ID)
	assert.Equal(t, "notice.1", pinned.NoticeVersion)
	assert.Empty(t, pinned.Name)
	replayed, err := save("create", "示例用户")
	require.NoError(t, err)
	assert.Equal(t, profile, replayed)
	_, err = save("create", "其他用户")
	assert.ErrorIs(t, err, ErrCashoutAssetConflict)
	_, err = store.PinProfile(ctx, 71, profile.ID, "quote-100", 3, "wechat", "second-order")
	assert.ErrorIs(t, err, ErrCashoutAssetConflict)
	draft, err := save("draft", "示例用户")
	require.NoError(t, err)
	now = draft.ExpiresAt
	_, err = store.PinProfile(ctx, 71, draft.ID, "quote-100", 3, "wechat", "late")
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	n, err := store.CleanupExpired(ctx, 3)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, err = store.PinProfile(ctx, 71, profile.ID, "quote-100", 3, "wechat", "place")
	require.NoError(t, err)
	_, err = store.Read(ctx, profile.ID, CashoutCollectionQR, "", "", 72)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	got, err := store.Read(ctx, profile.ID, CashoutCollectionQR, "", "", 71)
	require.NoError(t, err)
	assert.Equal(t, "示例用户", got.Name)
	assert.Equal(t, "image/png", got.MIME)
	encoded, err := common.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(encoded))
	data, err := os.ReadFile(filepath.Join(store.directory, profile.ID+".asset"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), got.Name)
	assert.NotContains(t, string(data), "quote-100")
	assert.NotContains(t, string(data), base64.StdEncoding.EncodeToString(got.Bytes))
}

func TestCashoutAssetsQRChecks(t *testing.T) {
	store := cashoutTestAssets(t)
	const ali = "https://qr.alipay.com/fkx123456789012"
	const wx = "wxp://f2f0EXAMPLE_CODE_11111"
	valid, err := store.SaveProfile(t.Context(), 5, "ok", "q", 1, "alipay", "用户", "告知书 1", bytes.NewReader(cashoutQRFixture(t, ali)))
	require.NoError(t, err)
	assert.Equal(t, "alipay", valid.Channel)
	assert.Equal(t, "告知书 1", valid.NoticeVersion)
	for _, tc := range []struct {
		channel string
		images  []string
	}{
		{"wechat", []string{ali}},
		{"alipay", []string{wx}},
		{"alipay", []string{ali, wx}},
		{"alipay", []string{"https://example.test/other"}},
		{"wechat", []string{"https://example.test/other"}},
	} {
		_, err := store.SaveProfile(t.Context(), 5, "bad", "q", 1, tc.channel, "用户", "1", bytes.NewReader(cashoutQRFixture(t, tc.images...)))
		assert.ErrorIs(t, err, ErrCashoutAssetInvalid, tc.images)
	}
	_, err = store.SaveProof(t.Context(), 5, "bad", "order", "attempt", strings.NewReader("not an image"))
	assert.ErrorIs(t, err, ErrCashoutAssetInvalid)
	_, err = store.SaveProof(t.Context(), 5, "huge", "order", "attempt", bytes.NewReader(make([]byte, CashoutImageMaxBytes+1)))
	assert.ErrorIs(t, err, ErrCashoutAssetTooLarge)
}

func TestCashoutAssetsProofAndIndependentRedactedImage(t *testing.T) {
	store := cashoutTestAssets(t)
	ctx := t.Context()
	img := image.NewRGBA(image.Rect(0, 0, 25, 30))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var jpegData bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpegData, img, nil))
	// The receipt is rotated to portrait coordinates by its EXIF orientation.
	exif := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 18, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	raw := append([]byte{0xff, 0xd8}, exif...)
	raw = append(raw, jpegData.Bytes()[2:]...)
	_, err := store.SaveProof(ctx, 8, "frames", "order-a", "attempt-a", io.MultiReader(bytes.NewReader(raw), bytes.NewReader(raw)))
	require.ErrorIs(t, err, ErrCashoutAssetInvalid)
	proof, err := store.SaveProof(ctx, 8, "success", "order-a", "attempt-a", bytes.NewReader(raw))
	require.NoError(t, err)
	_, err = store.Read(ctx, proof.ID, CashoutPayoutRedacted, "order-a", "attempt-a", 0)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	_, err = store.Read(ctx, proof.ID, CashoutPayoutProof, "order-b", "attempt-a", 0)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	_, err = store.Read(ctx, proof.ID, CashoutPayoutProof, "order-a", "attempt-b", 0)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	rects := []CashoutRect{{X: 0.21, Y: 0.21, Width: 0.1, Height: 0.1}}
	redacted, err := store.Redact(ctx, 8, "mask", "order-a", "attempt-a", proof.ID, 3, rects)
	require.NoError(t, err)
	assert.NotEqual(t, proof.ID, redacted.ID)
	assert.Equal(t, proof.ID, redacted.ProofID)
	assert.Equal(t, int64(3), redacted.ReceiptVersion)
	_, err = store.Redact(ctx, 8, "mask", "order-a", "attempt-a", proof.ID, 4, rects)
	assert.ErrorIs(t, err, ErrCashoutAssetConflict)
	_, err = store.Redact(ctx, 8, "mask", "order-a", "attempt-a", redacted.ID, 3, rects)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	for _, tc := range []CashoutRect{
		{X: 0.9, Y: 0, Width: .2, Height: 1}, {Width: math.NaN(), Height: .1}, {Width: .1, Height: 0},
		{X: -.1, Width: .1, Height: .1}, {X: math.Inf(1), Width: .5, Height: .5},
	} {
		_, err = store.Redact(ctx, 8, "invalid", "order-a", "attempt-a", proof.ID, 3, []CashoutRect{tc})
		assert.ErrorIs(t, err, ErrCashoutAssetInvalid)
	}
	visible, err := store.Read(ctx, redacted.ID, CashoutPayoutRedacted, "order-a", "attempt-a", 0)
	require.NoError(t, err)
	assert.NotContains(t, string(visible.Bytes), "Exif")
	pixels, err := png.Decode(bytes.NewReader(visible.Bytes))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 30, 25), pixels.Bounds())
	assert.Equal(t, color.RGBA{A: 255}, color.RGBAModel.Convert(pixels.At(6, 5)))
	assert.Equal(t, color.RGBA{A: 255}, color.RGBAModel.Convert(pixels.At(9, 7)))
	assert.Equal(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, color.RGBAModel.Convert(pixels.At(10, 7)))
	original, err := store.ReadOriginalProof(ctx, proof.ID, "order-a", "attempt-a")
	require.NoError(t, err)
	assert.Equal(t, raw, original.Bytes)
	preview, err := store.Read(ctx, proof.ID, CashoutPayoutProof, "order-a", "attempt-a", 0)
	require.NoError(t, err)
	assert.Equal(t, proof.Digest, preview.Digest)
	assert.NotContains(t, string(preview.Bytes), "Exif")
	previewImage, err := png.Decode(bytes.NewReader(preview.Bytes))
	require.NoError(t, err)
	assert.Equal(t, pixels.Bounds(), previewImage.Bounds())
	assert.Equal(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, color.RGBAModel.Convert(previewImage.At(9, 7)))
	store.now = func() time.Time { return time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC) }
	n, err := store.CleanupExpired(ctx, 100)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestCashoutAssetsRequirePrivateDirectoryAndConfiguredKeys(t *testing.T) {
	store := cashoutTestAssets(t)
	t.Setenv("KKAI_CASHOUT_ASSET_KEYS", "")
	_, err := NewCashoutAssets()
	assert.ErrorIs(t, err, ErrCashoutAssetUnavailable)
	require.NoError(t, os.Chmod(store.directory, 0755))
	_, err = store.Read(t.Context(), "not-found", CashoutPayoutProof, "order", "attempt", 0)
	assert.ErrorIs(t, err, ErrCashoutAssetUnavailable)
}

func TestCashoutAssetsConcurrentProfileReservation(t *testing.T) {
	store := cashoutTestAssets(t)
	second, err := NewCashoutAssets()
	require.NoError(t, err)
	ctx := t.Context()
	file := cashoutQRFixture(t, "wxp://f2f0EXAMPLE_CODE_11111")
	p, err := store.SaveProfile(ctx, 53, "profile", "quote", 1, "wechat", "示例", "v1", bytes.NewReader(file))
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for key, s := range map[string]*CashoutAssets{"order-a": store, "order-b": second} {
		go func() {
			<-start
			_, err := s.PinProfile(ctx, 53, p.ID, "quote", 1, "wechat", key)
			results <- err
		}()
	}
	close(start)
	assert.ElementsMatch(t, []error{nil, ErrCashoutAssetConflict}, []error{<-results, <-results})
}

func TestCashoutAssetsRetentionRequiresApprovedLedgerDecision(t *testing.T) {
	store := cashoutTestAssets(t)
	store.now = func() time.Time { return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) }
	ctx := t.Context()
	file := cashoutQRFixture(t, "wxp://f2f0EXAMPLE_CODE_11111")
	p, err := store.SaveProfile(ctx, 71, "draft", "quote", 1, "wechat", "示例用户", "1", bytes.NewReader(file))
	require.NoError(t, err)
	p, err = store.PinProfile(ctx, 71, p.ID, "quote", 1, "wechat", "apply-1")
	require.NoError(t, err)
	// A second application may have timed out after the ledger committed it.
	// Neither age nor omission from a successful retention page releases it.
	unknown, err := store.SaveProfile(ctx, 71, "draft-2", "quote-2", 1, "wechat", "示例用户", "1", bytes.NewReader(file))
	require.NoError(t, err)
	unknown, err = store.PinProfile(ctx, 71, unknown.ID, "quote-2", 1, "wechat", "apply-2")
	require.NoError(t, err)
	decision := cashoutRetiredProfile{ProfileID: p.ID, UserID: 71, ProfileDigest: p.Digest, CashoutID: "TX01", OperationID: "apply-1"}
	before := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	wrong := decision
	wrong.OperationID = "apply-2"
	assert.ErrorIs(t, store.expireUnpaidProfile(ctx, wrong, before), ErrCashoutAssetConflict)
	wrong = decision
	wrong.UserID = 72
	assert.ErrorIs(t, store.expireUnpaidProfile(ctx, wrong, before), ErrCashoutAssetConflict)
	wrong = decision
	wrong.ProfileDigest = strings.Repeat("x", 64)
	assert.ErrorIs(t, store.expireUnpaidProfile(ctx, wrong, before), ErrCashoutAssetConflict)
	assert.ErrorIs(t, store.expireUnpaidProfile(ctx, decision, store.now().Unix()), ErrCashoutAssetConflict)

	proof, err := store.SaveProof(ctx, 71, "proof", "TX01", "A1", bytes.NewReader(file))
	require.NoError(t, err)
	wrong = decision
	wrong.ProfileID, wrong.ProfileDigest = proof.ID, proof.Digest
	assert.ErrorIs(t, store.expireUnpaidProfile(ctx, wrong, before), ErrCashoutAssetConflict)

	t.Setenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS", "")
	t.Setenv("INVITATION_CASHOUT_URL", "")
	require.ErrorIs(t, RunCashoutAssetCleanup(ctx), ErrCashoutUnavailable)
	_, err = store.Read(ctx, p.ID, CashoutCollectionQR, "", "", 71)
	require.NoError(t, err)
	t.Setenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS", "0")
	require.ErrorIs(t, RunCashoutAssetCleanup(ctx), ErrCashoutAssetInvalid)
	t.Setenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS", "")
	_, err = store.Read(ctx, p.ID, CashoutCollectionQR, "", "", 71)
	require.NoError(t, err)
	const secret = "cashout-retention-test-secret-000000000000"
	t.Setenv("INVITATION_CASHOUT_SECRET_FILE", "")
	t.Setenv("INVITATION_CASHOUT_SECRET", secret)
	for _, response := range []struct {
		body    string
		wantErr error
	}{
		{`{"success":true,"data":{"items":[]}}`, nil},
		{`{"success":true,"data":{}}`, ErrCashoutAssetUnavailable},
		{`{"success":true,"data":{"items":[{"cashoutId":"TX01"}]}}`, ErrCashoutAssetConflict},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write([]byte(response.body))
			assert.NoError(t, err)
		}))
		t.Setenv("INVITATION_CASHOUT_URL", server.URL+"/api/internal/cashouts")
		err := RunCashoutAssetCleanup(ctx)
		server.Close()
		require.ErrorIs(t, err, response.wantErr)
		for _, id := range []string{p.ID, unknown.ID} {
			_, err := store.Read(ctx, id, CashoutCollectionQR, "", "", 71)
			require.NoError(t, err)
		}
		_, err = store.ReadOriginalProof(ctx, proof.ID, "TX01", "A1")
		require.NoError(t, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Len(t, r.Header.Get("X-Cashout-Signature"), 64)
		var command struct {
			Action  string `json:"action"`
			Payload struct {
				Before int64 `json:"before"`
				Limit  int   `json:"limit"`
			} `json:"payload"`
		}
		assert.NoError(t, common.DecodeJson(r.Body, &command))
		assert.Equal(t, "assets-expire", command.Action)
		assert.Positive(t, command.Payload.Limit)
		assert.Greater(t, command.Payload.Before, before)
		body, err := common.Marshal(map[string]any{"success": true, "data": map[string]any{"items": []cashoutRetiredProfile{decision}}})
		assert.NoError(t, err)
		_, err = w.Write(body)
		assert.NoError(t, err)
	}))
	defer server.Close()
	t.Setenv("INVITATION_CASHOUT_URL", server.URL+"/api/internal/cashouts")
	require.NoError(t, RunCashoutAssetCleanup(ctx))
	require.NoError(t, RunCashoutAssetCleanup(ctx))
	_, err = store.Read(ctx, p.ID, CashoutCollectionQR, "", "", 71)
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	kept, err := store.Read(ctx, unknown.ID, CashoutCollectionQR, "", "", 71)
	require.NoError(t, err)
	assert.Equal(t, "示例用户", kept.Name)
	assert.Equal(t, unknown.Digest, kept.Digest)
	_, err = store.SaveProfile(ctx, 71, "draft", "quote", 1, "wechat", "示例用户", "1", bytes.NewReader(file))
	assert.ErrorIs(t, err, ErrCashoutAssetNotFound)
	original, err := store.ReadOriginalProof(ctx, proof.ID, "TX01", "A1")
	require.NoError(t, err)
	assert.Equal(t, file, original.Bytes)
}

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func responsesImageTestContext(t *testing.T, handler http.HandlerFunc) (*gin.Context, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	configureSSRFTestFetchSetting(t)
	fetch := system_setting.GetFetchSetting()
	fetch.AllowPrivateIp = true
	fetch.AllowedPorts = []string{mustParseURL(t, srv.URL).Port()}

	client, measure, size := ssrfProtectedHTTPClient, constant.GetMediaToken, constant.MaxFileDownloadMB
	disk := common.GetDiskCacheConfig()
	t.Cleanup(func() {
		ssrfProtectedHTTPClient.CloseIdleConnections()
		ssrfProtectedHTTPClient, constant.GetMediaToken, constant.MaxFileDownloadMB = client, measure, size
		common.SetDiskCacheConfig(disk)
	})
	ssrfProtectedHTTPClient = newProtectedFetchHTTPClient()
	constant.GetMediaToken, constant.MaxFileDownloadMB = true, 1
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, MaxSizeMB: 64, Path: t.TempDir()})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-6.3-astra")
	t.Cleanup(func() {
		CleanupFileSources(c)
		entries, err := os.ReadDir(common.GetDiskCacheDir())
		if !os.IsNotExist(err) {
			assert.NoError(t, err)
			assert.Empty(t, entries)
		}
	})
	return c, srv.URL
}

func TestResponsesImageParallelCount(t *testing.T) {
	small, large := imageArchiveTestPNG(t, 32, 32), imageArchiveTestPNG(t, 1024, 768)
	var calls, active, peak atomic.Int32
	ready := make(chan struct{})
	c, base := responsesImageTestContext(t, func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); old < n; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if calls.Add(1) == 4 {
			close(ready)
		}
		select {
		case <-ready:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "image/png")
		if r.URL.Query().Get("size") == "large" {
			_, _ = w.Write(large)
		} else {
			_, _ = w.Write(small)
		}
	})
	meta := &types.TokenCountMeta{}
	for _, suffix := range []string{"/one?size=large", "/one?size=small", "/two", "/three", "/four", "/one?size=large"} {
		meta.Files = append(meta.Files, types.NewImageFileMeta(types.NewURLFileSource(base+suffix), ""))
	}
	meta.Files[5].Detail = "low"
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true}
	got, err := CountRequestToken(c, meta, info)
	require.NoError(t, err)
	assert.EqualValues(t, 4, peak.Load())
	assert.EqualValues(t, 5, calls.Load())
	// A duplicate URL is fetched once but each occurrence has its own detail level.
	want := 4*tokenkit.ImageTokens("gpt-6.3-astra", tokenkit.Image{Width: 32, Height: 32}) +
		tokenkit.ImageTokens("gpt-6.3-astra", tokenkit.Image{Width: 1024, Height: 768}) +
		tokenkit.ImageTokens("gpt-6.3-astra", tokenkit.Image{Width: 1024, Height: 768, Detail: "low"})
	assert.Equal(t, want, got)
	assert.Equal(t, want, common.GetContextKeyInt(c, constant.ContextKeyPromptTokens))
	assert.Same(t, meta.Files[0].Source.GetCache(), meta.Files[5].Source.GetCache())
	// A later consumer gets the same complete file, without a second download.
	data, err := LoadFileSource(c, types.NewURLFileSource(base+"/two"))
	require.NoError(t, err)
	assert.Same(t, meta.Files[2].Source.GetCache(), data)
	assert.True(t, data.IsDisk())
	assert.EqualValues(t, 5, calls.Load())
}

func TestResponsesImageFailedBatchClosesFiles(t *testing.T) {
	payload := imageArchiveTestPNG(t, 16, 16)
	var calls, waiting atomic.Int32
	ready := make(chan struct{})
	c, base := responsesImageTestContext(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/0":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		case "/4":
			// Only the successful file can free a slot for this failure.
			select {
			case <-ready:
				w.WriteHeader(http.StatusForbidden)
			case <-r.Context().Done():
			}
		default:
			if waiting.Add(1) == 3 {
				close(ready)
			}
			<-r.Context().Done()
		}
	})
	meta := &types.TokenCountMeta{}
	for i := range 6 {
		meta.Files = append(meta.Files, types.NewImageFileMeta(types.NewURLFileSource(base+"/"+strconv.Itoa(i)), ""))
	}
	got, err := CountRequestToken(c, meta, &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true})
	require.ErrorContains(t, err, "status code: 403")
	assert.Zero(t, got)
	assert.EqualValues(t, 5, calls.Load())
	_, set := common.GetContextKey(c, constant.ContextKeyPromptTokens)
	assert.False(t, set)
	for _, f := range meta.Files {
		assert.False(t, f.Source.HasCache())
	}
	entries, err := os.ReadDir(common.GetDiskCacheDir())
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestResponsesImageMediaPolicy(t *testing.T) {
	var hits atomic.Int32
	c, base := responsesImageTestContext(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-"))
	})
	meta := &types.TokenCountMeta{Files: []*types.FileMeta{types.NewImageFileMeta(types.NewURLFileSource(base+"/one"), "")}}
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true}
	constant.GetMediaToken = false
	_, err := CountRequestToken(c, meta, info)
	require.NoError(t, err)
	assert.Zero(t, hits.Load())
	constant.GetMediaToken = true
	got, err := CountRequestToken(c, meta, info)
	require.NoError(t, err)
	assert.Equal(t, 4096, got, "the fetched MIME type still controls accounting")
	assert.EqualValues(t, 1, hits.Load())
}

func TestResponsesImageWorkerEnforcesDownloadLimit(t *testing.T) {
	var posts atomic.Int32
	c, base := responsesImageTestContext(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Content-Type") == "application/json" {
			posts.Add(1)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, (1<<20)+1))
	})
	worker, client := system_setting.WorkerUrl, httpClient
	t.Cleanup(func() {
		httpClient.CloseIdleConnections()
		system_setting.WorkerUrl, httpClient = worker, client
	})
	system_setting.WorkerUrl, httpClient = base, &http.Client{}
	source := types.NewURLFileSource(strings.Replace(base, "http:", "https:", 1) + "/large")
	meta := &types.TokenCountMeta{Files: []*types.FileMeta{types.NewImageFileMeta(source, "")}}
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true}
	_, err := CountRequestToken(c, meta, info)
	require.ErrorContains(t, err, "file size exceeds maximum")
	assert.EqualValues(t, 1, posts.Load())
	assert.False(t, source.HasCache())
}

func TestResponsesImageCancelAcrossRequests(t *testing.T) {
	// Three concurrent requests share an origin. When eight transfers have
	// started, cancel both the in-flight and still queued work.
	parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	_, base := responsesImageTestContext(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 8 {
			cancel()
		}
		<-r.Context().Done()
	})
	done := make(chan error, 3)
	for range 3 {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(parent, http.MethodPost, "/v1/responses", nil)
		go func() {
			meta := &types.TokenCountMeta{}
			for i := range 4 {
				meta.Files = append(meta.Files, types.NewImageFileMeta(types.NewURLFileSource(base+"/"+strconv.Itoa(i)), ""))
			}
			_, err := CountRequestToken(c, meta, &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true})
			done <- err
		}()
	}
	for range 3 {
		assert.ErrorIs(t, <-done, context.Canceled)
	}
	assert.EqualValues(t, 8, calls.Load())
}

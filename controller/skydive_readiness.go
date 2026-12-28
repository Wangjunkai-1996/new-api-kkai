package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type skyWorkerCache struct {
	sync.Mutex
	python, path string

	ok    bool
	until time.Time
}

var skyWorkerCheck, skyVideoCheck, skyRTCCheck, skyBoundCheck, skyInkCheck skyWorkerCache

func skyBoundEnv(env []string, profile string) []string {
	if profile == skyInkProfile {
		env = append(env, "KKAI_SKYDIVE_INK=1")
	}
	return append(env, "KKAI_SKYDIVE_RTC_BOUND=1")
}

func skyVideoReady(parent context.Context, profile string) bool {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if profile == skyInkProfile {
		return skyInkCheck.ready(ctx, profile)
	}
	if profile == skyBoundProfile {
		return skyBoundCheck.ready(ctx, profile)
	}
	if profile == skyRTCProfile {
		return skyRTCCheck.ready(ctx, profile)
	}
	return skyVideoCheck.ready(ctx, profile)
}

// UID 10007 has no passwd entry in distroless. platformdirs needs a fixed
// home even on a read-only filesystem. Never inherit service credentials.
func skyWorkerEnv() []string {
	return []string{"LANG=C.UTF-8", "PATH=/usr/bin:/bin", "HOME=/var/empty"}
}

// A worker can be absent even when its absolute path was configured. Check
// imports and the media codec in the same environment as an actual call.
func (check *skyWorkerCache) ready(ctx context.Context, profile string) bool {
	python, path := os.Getenv("KKAI_SKYDIVE_PYTHON"), os.Getenv("KKAI_SKYDIVE_WORKER")

	check.Lock()
	defer check.Unlock()
	if check.python == python && check.path == path && time.Now().Before(check.until) {
		return check.ok
	}
	if ctx.Err() != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, python, "-IBu", path, "--check")
	cmd.Dir = "/"
	cmd.Env = skyWorkerEnv()

	expected := "lease-v1"
	if profile != "" {
		cmd.Env = append(cmd.Env, "KKAI_SKYDIVE_H264_PROBE=1")
		if skyBoundTransport(profile) {
			cmd.Env = skyBoundEnv(cmd.Env, profile)
		} else if profile == skyRTCProfile {
			cmd.Env = append(cmd.Env, "KKAI_SKYDIVE_RTC_LOCAL=1")
		}
		expected += " " + profile
	}
	out, err := cmd.Output()
	check.ok = err == nil && string(out) == expected+"\n"
	check.python, check.path = python, path
	check.until = time.Now().Add(5 * time.Second)
	if check.ok {
		check.until = time.Now().Add(30 * time.Second)
	}
	return check.ok
}

// Managed deployments mount the internal service key only in the serving
// container. Never copy it into the gateway process environment or a worker.
func skyServiceConfigured() bool {
	// Only standalone development binaries may use the in-process fixture key.
	if common.SchemaManagementMode == common.SchemaManagementRuntime &&
		os.Getenv(common.NodeRoleEnvironmentVariable) == "" && os.Getenv("NODE_TYPE") == "" &&
		os.Getenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE") == "" {
		return os.Getenv("KKAI_SKYDIVE_SERVICE_KEY") != ""
	}
	return os.Getenv(common.NodeRoleEnvironmentVariable) == string(common.NodeRoleServing) &&
		os.Getenv("KKAI_SKYDIVE_LEASE_URL") == "https://lumen-d7e11.kkrich.ltd/backend-api/codex/skydive/lease" &&
		os.Getenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE") == "/run/secrets/skydive_service_key" &&
		os.Getenv("KKAI_SKYDIVE_SERVICE_KEY") == ""
}

func readSkyServiceKey(path string) (string, error) {
	invalid := errors.New("Skydive service credential unavailable")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0400 || info.Size() < 16 || info.Size() > 4098 {
		return "", invalid
	}
	file, err := os.Open(path)
	if err != nil {
		return "", invalid
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm() != 0400 {
		return "", invalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4099))
	if err != nil || int64(len(raw)) != info.Size() {
		return "", invalid
	}
	key := string(raw)
	if strings.HasSuffix(key, "\n") {
		key = strings.TrimSuffix(key[:len(key)-1], "\r")
	}
	if len(key) < 16 || len(key) > 4096 {
		return "", invalid
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", invalid
		}
	}
	return key, nil
}

func skyPost(ctx context.Context, body []byte) (*http.Response, error) {
	if !skyServiceConfigured() {
		return nil, errors.New("Skydive service is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("KKAI_SKYDIVE_LEASE_URL"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	key := os.Getenv("KKAI_SKYDIVE_SERVICE_KEY")
	if path := os.Getenv("NEWAPI_SKYDIVE_SERVICE_KEY_FILE"); path != "" {
		key, err = readSkyServiceKey(path)
		if err != nil {
			return nil, err
		}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client.Do(req)
}

// Probe twice, at quote and again before a hold. Never send client media or
// credentials and never rely on a successful probe to grant a lease.
func skyReadiness(parent context.Context, header http.Header) int {
	if !model.SkydiveAccountingReady() {
		return http.StatusServiceUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	if !skyWorkerCheck.ready(ctx, "") {
		return http.StatusServiceUnavailable
	}
	resp, err := skyPost(ctx, []byte(`{"model":"skydive","probe":true}`))
	if err != nil {
		return http.StatusServiceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		if values := resp.Header.Values("Retry-After"); len(values) == 1 {
			if seconds, err := strconv.ParseUint(values[0], 10, 31); err == nil && seconds > 0 {
				header.Set("Retry-After", strconv.FormatUint(seconds, 10))
			}
		}
		return http.StatusTooManyRequests
	}
	// Worker --check is local. The remote lease protocol must also provide
	// order correlation and the restricted admission policy before any hold.
	if resp.StatusCode != http.StatusNoContent || len(resp.Header.Values("X-KKAI-Skydive")) != 1 || resp.Header.Get("X-KKAI-Skydive") != "lease-v2" {
		return http.StatusServiceUnavailable
	}
	return http.StatusNoContent
}

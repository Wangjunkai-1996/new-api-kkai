package controller

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"
)

var skyWorkerCheck struct {
	sync.Mutex
	python, path string
	ok           bool
	until        time.Time
}

// A worker can be absent even when its absolute path was configured. Check
// imports and the media codec in the same environment as an actual call.
func skyWorkerReady(ctx context.Context) bool {
	python, path := os.Getenv("KKAI_SKYDIVE_PYTHON"), os.Getenv("KKAI_SKYDIVE_WORKER")
	check := &skyWorkerCheck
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
	cmd.Env = []string{"LANG=C.UTF-8", "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	check.ok = err == nil && string(out) == "lease-v1\n"
	check.python, check.path = python, path
	check.until = time.Now().Add(5 * time.Second)
	if check.ok {
		check.until = time.Now().Add(30 * time.Second)
	}
	return check.ok
}

func skyPost(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("KKAI_SKYDIVE_LEASE_URL"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+os.Getenv("KKAI_SKYDIVE_SERVICE_KEY"))
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client.Do(req)
}

// Probe twice, at quote and again before a hold. Never send client media or
// credentials and never rely on a successful probe to grant a lease.
func skyReady(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	if !skyWorkerReady(ctx) {
		return false
	}
	resp, err := skyPost(ctx, []byte(`{"model":"skydive","probe":true}`))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent && resp.Header.Get("X-KKAI-Skydive") == "lease-v1"
}

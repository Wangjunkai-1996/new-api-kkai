package qualitynotice

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func qualityDraft(t *testing.T) Draft {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile("../../docs/kkai/gpt-quality-guarantee/development/materials/" + name)
		require.NoError(t, err)
		return string(b)
	}
	return Draft{Campaign: "kkai-gpt-quality-guarantee-v1", Origin: "https://api.kkai.win", Subject: "KKAI 小站｜测出 GPT 降智，这段额度我们退", Text: read("email.txt"), HTML: read("email.html")}
}

func optIn(string) (Preferences, error) {
	return Preferences{Subscribed: true, Deliverable: true, UnsubscribeURL: "https://api.kkai.win/preview-only?sample=1&locale=zh"}, nil
}

func TestQualitySnapshotAndSecondCheck(t *testing.T) {
	d := qualityDraft(t)
	users := []Registration{
		{1, 0, true, " One@Example.invalid "}, {2, 0, true, "one@example.invalid"},
		{3, 1, true, "tenant@example.invalid"}, {4, 0, false, "guest@example.invalid"},
		{5, 0, true, ""}, {6, 0, true, "bad address"},
		{7, 0, true, "no@example.invalid"}, {8, 0, true, "reject@example.invalid"},
		{9, 0, true, "later@example.invalid"}, {10, 0, true, "bounce@example.invalid"},
	}
	lookups := map[string]int{}
	consent := func(addr string) (Preferences, error) {
		lookups[addr]++
		p, _ := optIn(addr)
		switch addr {
		case "no@example.invalid":
			p.Subscribed = false
		case "reject@example.invalid":
			p.Deliverable = false
		case "later@example.invalid":
			p.Subscribed = lookups[addr] == 1
		case "bounce@example.invalid":
			p.Deliverable = lookups[addr] == 1
		}
		return p, nil
	}
	preview, err := Prepare(d, users, consent)
	require.NoError(t, err)
	require.Equal(t, 6, preview.Report().Excluded)
	require.Equal(t, 1, preview.Report().Duplicates)
	require.Equal(t, 3, preview.Report().Counts[Queued])
	users[0].Address = "changed@example.invalid"
	var inbox Inbox
	now := time.Unix(1, 0)
	require.NoError(t, preview.Collect(now, 50, &inbox))
	require.Len(t, inbox.Messages, 1)
	require.Equal(t, 2, preview.Report().Counts[Suppressed])
	require.Equal(t, 2, lookups["one@example.invalid"])
	require.Len(t, lookups, 5)
	m := inbox.Messages[0]
	require.Contains(t, m.HTML, "sample=1&amp;locale=zh")
	require.Contains(t, m.Text, "sample=1&locale=zh")
	report := fmt.Sprint(preview.Report())
	require.NotContains(t, report, "@")
	require.NotContains(t, report, "sample=")
	replay, err := Prepare(d, users[1:2], optIn)
	require.NoError(t, err)
	require.NoError(t, replay.Collect(now, 1, &inbox))
	require.Len(t, inbox.Messages, 1)
	d.Campaign = "rehearsal-two"
	another, err := Prepare(d, users[1:2], optIn)
	require.NoError(t, err)
	require.NoError(t, another.Collect(now, 1, &inbox))
	require.Len(t, inbox.Messages, 2)
}

func TestQualityRejectIncompleteMaterials(t *testing.T) {
	draft := qualityDraft(t)
	user := []Registration{{1, 0, true, "test@example.invalid"}}
	for _, mutate := range []func(*Draft){
		func(d *Draft) { d.Subject += "\r\n" },
		func(d *Draft) { d.HTML = strings.ReplaceAll(d.HTML, unsubscribe, "") },
		func(d *Draft) { d.Text += " {{publish_date}}" },
		func(d *Draft) { d.Text = strings.ReplaceAll(d.Text, unsubscribe, "") },
		func(d *Draft) { d.HTML = strings.ReplaceAll(d.HTML, d.Origin, "https://other.invalid") },
		func(d *Draft) { d.Text = strings.ReplaceAll(d.Text, "/usage-logs", "/unknown") },
	} {
		d := draft
		mutate(&d)
		_, err := Prepare(d, user, optIn)
		require.ErrorIs(t, err, ErrDraft)
	}
	for _, link := range []string{"", "{{unsubscribe_url}}", "https://api.kkai.win@other.invalid/path", "http://api.kkai.win/path", "https://other.invalid/path"} {
		_, err := Prepare(draft, user, func(s string) (Preferences, error) { p, _ := optIn(s); p.UnsubscribeURL = link; return p, nil })
		require.ErrorIs(t, err, ErrDraft)
	}
	_, err := Prepare(draft, user, nil)
	require.ErrorIs(t, err, ErrPreferences)
	calls := 0
	p, err := Prepare(draft, user, func(s string) (Preferences, error) {
		calls++
		if calls == 1 {
			return optIn(s)
		}
		return Preferences{}, errors.New(s)
	})
	require.NoError(t, err)
	var inbox Inbox
	require.ErrorIs(t, p.Collect(time.Unix(1, 0), 1, &inbox), ErrPreferences)
	require.Empty(t, inbox.Messages)
}

func TestQualityUnknownAndBouncedAreNotRetried(t *testing.T) {
	users := []Registration{{1, 0, true, "a@example.invalid"}, {2, 0, true, "b@example.invalid"}, {3, 0, true, "c@example.invalid"}}
	p, err := Prepare(qualityDraft(t), users, optIn)
	require.NoError(t, err)
	inbox := &Inbox{Outcomes: []Outcome{Bounced, Unknown, NotDelivered, Accepted, Accepted}}
	now := time.Unix(1, 0)
	require.ErrorIs(t, p.Collect(now, 51, inbox), ErrBatch)
	require.NoError(t, p.Collect(now, 2, inbox))
	require.ErrorIs(t, p.Collect(now.Add(time.Second), 2, inbox), ErrBatch)
	require.NoError(t, p.Collect(now.Add(time.Minute), 2, inbox))
	require.NoError(t, p.Collect(now.Add(2*time.Minute), 2, inbox))
	require.Equal(t, []int{1, 2, 3, 3}, inbox.Sequences)
	require.Equal(t, 1, p.Report().Counts[Unknown])
	require.ErrorIs(t, p.Reconcile(1, NotDelivered), ErrOutcome)
	require.NoError(t, p.Reconcile(2, NotDelivered))
	require.NoError(t, p.Collect(now.Add(3*time.Minute), 2, inbox))
	require.Equal(t, []int{1, 2, 3, 3, 2}, inbox.Sequences)
	require.Equal(t, 2, p.Report().Counts[Accepted])
	require.Equal(t, 1, p.Report().Counts[Bounced])
}

func TestQualityLaunchCopy(t *testing.T) { require.Equal(t, qualityDraft(t), LaunchDraft()) }

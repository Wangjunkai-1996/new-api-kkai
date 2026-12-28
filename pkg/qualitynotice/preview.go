// Package qualitynotice rehearses product updates against a local inbox.
// There is no network transport, application route or database dependency.
// A preview and its duplicate/bounce history live only in this process.
package qualitynotice

import (
	"crypto/sha256"
	"errors"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	htmlparser "golang.org/x/net/html"
)

const unsubscribe = "{{unsubscribe_url}}"

var (
	ErrDraft       = errors.New("invalid draft or product link")
	ErrPreferences = errors.New("product preference lookup unavailable")
	ErrBatch       = errors.New("invalid or premature preview batch")
	ErrOutcome     = errors.New("invalid delivery reconciliation")
	webAddress     = regexp.MustCompile("(?i)https?://[^[:space:]]+")
	campaignID     = regexp.MustCompile("^[A-Za-z0-9_-]{1,80}$")
)

type Draft struct {
	Campaign, Subject, HTML, Text string
	// Independently supplied expected origin. Do not infer it from the draft.
	Origin string
}

type Registration struct {
	UserID, TenantID int
	Registered       bool
	Address          string
}

// Preferences has a separate purpose from transactional account notices.
// Missing preferences and unknown delivery eligibility fail closed.
type Preferences struct {
	Subscribed, Deliverable bool
	UnsubscribeURL          string
}

type Lookup func(address string) (Preferences, error)

func (d Draft) validate() error {
	origin, err := url.Parse(d.Origin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || "https://"+origin.Host != d.Origin || !campaignID.MatchString(d.Campaign) || strings.TrimSpace(d.Subject) == "" || strings.ContainsAny(d.Subject, "\r\n") {
		return ErrDraft
	}
	for _, body := range []string{d.HTML, d.Text} {
		if strings.Count(body, unsubscribe) != 1 || unresolved(strings.ReplaceAll(body, unsubscribe, "")) {
			return ErrDraft
		}
	}
	if unresolved(d.Subject) {
		return ErrDraft
	}
	want := map[string]bool{d.Origin + "/group-status": true, d.Origin + "/usage-logs": true}
	for _, link := range webAddress.FindAllString(d.Text, -1) {
		if !want[link] {
			return ErrDraft
		}
		delete(want, link)
	}
	if len(want) != 0 {
		return ErrDraft
	}
	want = map[string]bool{d.Origin + "/group-status": true, d.Origin + "/usage-logs": true, unsubscribe: true}
	tokens := htmlparser.NewTokenizer(strings.NewReader(d.HTML))
	for {
		switch tokens.Next() {
		case htmlparser.ErrorToken:
			if tokens.Err() != io.EOF || len(want) > 0 {
				return ErrDraft
			}
			return nil
		case htmlparser.StartTagToken, htmlparser.SelfClosingTagToken:
			tok := tokens.Token()
			if tok.Data == "base" || tok.Data == "script" || tok.Data == "form" {
				return ErrDraft
			}
			for _, attr := range tok.Attr {
				if attr.Key == "src" {
					return ErrDraft
				}
				if attr.Key == "href" {
					if tok.Data != "a" || !want[attr.Val] {
						return ErrDraft
					}
					delete(want, attr.Val)
				}
			}
		}
	}
}

func unresolved(s string) bool { return strings.Contains(s, "{{") || strings.Contains(s, "}}") }

type Message struct {
	Subject, HTML, Text string
}

func (d Draft) render(link string) (Message, error) {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Path == "" || u.Path == "/" || u.Scheme+"://"+u.Host != d.Origin || strings.ContainsAny(link, "\r\n\t <>") || unresolved(link) {
		return Message{}, ErrDraft
	}
	out := Message{Subject: d.Subject, HTML: strings.ReplaceAll(d.HTML, unsubscribe, html.EscapeString(link)), Text: strings.ReplaceAll(d.Text, unsubscribe, link)}
	if unresolved(out.HTML) || unresolved(out.Text) {
		return Message{}, ErrDraft
	}
	return out, nil
}

type Outcome string

const (
	Queued       Outcome = "queued"
	Accepted     Outcome = "accepted"
	Bounced      Outcome = "bounced"
	Suppressed   Outcome = "suppressed"
	Unknown      Outcome = "unknown"
	NotDelivered Outcome = "not_delivered"
)

// Collector is sealed to this package. Only an isolated recorder may consume
// a preview. It receives a sequence number and rendered content, no address.
type Collector interface {
	capture(key [32]byte, run *runID, sequence int, message Message) Outcome
}

// Inbox records bodies for private local inspection. Its scripted outcomes
// simulate delivery reports. Only aggregate Report values should be logged.
type Inbox struct {
	mu        sync.Mutex
	owners    map[[32]byte]*runID
	Sequences []int
	Outcomes  []Outcome
	Messages  []Message
}

// A single inbox also guards against re-import of the same campaign list.
type runID struct{ marker byte }

func (i *Inbox) capture(key [32]byte, run *runID, sequence int, m Message) Outcome {
	if i == nil {
		return Unknown
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.owners == nil {
		i.owners = make(map[[32]byte]*runID)
	}
	if first := i.owners[key]; first != nil && first != run {
		return Suppressed
	}
	i.owners[key] = run
	i.Sequences = append(i.Sequences, sequence)
	n := len(i.Messages)
	i.Messages = append(i.Messages, m)
	if n < len(i.Outcomes) {
		return i.Outcomes[n]
	}
	return Accepted
}

type Report struct {
	Excluded, Duplicates, Attempts int
	Counts                         map[Outcome]int
}
type recipient struct {
	address  string
	state    Outcome
	attempts int
}

type Preview struct {
	run                  runID
	mu                   sync.Mutex
	draft                Draft
	lookup               Lookup
	list                 []recipient
	excluded, duplicates int
	next                 time.Time
}

// Prepare freezes exactly one recipient list per campaign rehearsal. The list
// cannot be appended to between batches. All eligibility checks use normalized
// addresses, so user aliases cannot bypass an address-level opt-out.
func Prepare(d Draft, users []Registration, lookup Lookup) (*Preview, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	if lookup == nil {
		return nil, ErrPreferences
	}
	p := &Preview{draft: d, lookup: lookup}
	seen := map[string]bool{}
	for _, user := range users {
		if user.UserID <= 0 || user.TenantID != 0 || !user.Registered {
			p.excluded++
			continue
		}
		address := NormalizeAddress(user.Address)
		if address == "" {
			p.excluded++
			continue
		}
		if seen[address] {
			p.duplicates++
			continue
		}
		seen[address] = true
		pref, err := lookup(address)
		if err != nil {
			return nil, ErrPreferences
		}
		if !pref.Subscribed || !pref.Deliverable {
			p.excluded++
			continue
		}
		if _, err := d.render(pref.UnsubscribeURL); err != nil {
			return nil, err
		}
		p.list = append(p.list, recipient{address: address, state: Queued})
	}
	return p, nil
}

// Collect allows at most 50 simulated attempts per minute. Only confirmed
// non-deliveries are retryable and each is limited to three attempts.
func (p *Preview) Collect(now time.Time, limit int, inbox Collector) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if inbox == nil || limit < 1 || limit > 50 || now.IsZero() || now.Before(p.next) {
		return ErrBatch
	}
	p.next = now.Add(time.Minute)
	for idx := range p.list {
		r := &p.list[idx]
		if r.state != Queued && (r.state != NotDelivered || r.attempts >= 3) {
			continue
		}
		pref, err := p.lookup(r.address)
		if err != nil {
			return ErrPreferences
		}
		if !pref.Subscribed || !pref.Deliverable {
			r.state = Suppressed
			continue
		}
		m, err := p.draft.render(pref.UnsubscribeURL)
		if err != nil {
			return err
		}
		r.state = Unknown
		r.attempts++
		key := sha256.Sum256([]byte(p.draft.Campaign + "\x00" + r.address))
		outcome := inbox.capture(key, &p.run, idx+1, m)
		switch outcome {
		case Accepted, Bounced, NotDelivered, Suppressed:
			r.state = outcome
		}
		limit--
		if limit == 0 {
			break
		}
	}
	return nil
}

// Reconcile records a verified result for an ambiguous receipt. Sequence
// numbers refer to the frozen list and do not identify the actual recipient.
func (p *Preview) Reconcile(sequence int, confirmed Outcome) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sequence < 1 || sequence > len(p.list) || p.list[sequence-1].state != Unknown {
		return ErrOutcome
	}
	switch confirmed {
	case Accepted, NotDelivered, Bounced:
		p.list[sequence-1].state = confirmed
		return nil
	default:
		return ErrOutcome
	}
}

func (p *Preview) Report() Report {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := Report{Excluded: p.excluded, Duplicates: p.duplicates, Counts: map[Outcome]int{}}
	for _, r := range p.list {
		result.Counts[r.state]++
		result.Attempts += r.attempts
	}
	return result
}

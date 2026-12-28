package service

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	CandyInterval  = 5 * time.Minute
	CandyPassed    = "passed"
	CandySuspected = "suspected"
	CandyDegraded  = "degraded"
	CandyWrong     = CandySuspected
	CandyFailed    = "failed"
)

var candyAnswerNumber = regexp.MustCompile(`[-−]?[0-9]+(?:\.[0-9]+)?`)

// ClassifyCandyAnswer accepts a standalone 21 anywhere in the completed answer.
// Only answers without 21 are graded by their last number.
func ClassifyCandyAnswer(answer string) string {
	numbers := candyAnswerNumber.FindAllString(strings.TrimSpace(answer), -1)
	if len(numbers) == 0 {
		return CandyFailed
	}
	if slices.Contains(numbers, "21") {
		return CandyPassed
	}
	if numbers[len(numbers)-1] == "29" {
		return CandyDegraded
	}
	return CandySuspected
}

type CandySample struct {
	ProbeID       string `json:"probe_id,omitempty"`
	ArchiveAnswer string `json:"-"`
	Model         string `json:"model"`
	Status        string `json:"status"`
	Answer        string `json:"answer,omitempty"`
	Reason        string `json:"reason,omitempty"`
	CheckedAt     int64  `json:"checked_at"`
}

type GroupCandyCheck struct {
	Model        string       `json:"model"`
	Unavailable  bool         `json:"unavailable,omitempty"`
	RecentEvents []CandyEvent `json:"recent_events"`
}

type CandyEvent struct {
	ProbeID     string `json:"probe_id,omitempty"`
	CheckedAtMS int64  `json:"checked_at_ms,omitempty"`
	Timestamp   int64  `json:"ts"`
	Status      string `json:"status"`
	Answer      string `json:"answer,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// Share the decoded rounds across viewers for a single live refresh interval.
// Each response still filters by visible group and configured model.
var candyHistory struct {
	sync.Mutex
	fetchedAt time.Time
	rounds    []map[string]CandySample
}

func recentCandyRounds(now time.Time) ([]map[string]CandySample, error) {
	candyHistory.Lock()
	defer candyHistory.Unlock()
	if age := now.Sub(candyHistory.fetchedAt); age >= 0 && age < 15*time.Second {
		return candyHistory.rounds, nil
	}
	raw, err := model.RecentGroupCandyResults(kkaiGroupRecentEventLimit)
	if err != nil {
		return nil, err
	}
	rounds := make([]map[string]CandySample, len(raw))
	for i, data := range raw {
		if common.UnmarshalJsonStr(data, &rounds[i]) != nil {
			rounds[i] = nil
		}
	}
	candyHistory.fetchedAt, candyHistory.rounds = now, rounds
	return rounds, nil
}

func groupCandyChecks(now time.Time, visible []string) map[string]*GroupCandyCheck {
	targets := model.GroupCandyModels()
	checks := make(map[string]*GroupCandyCheck)
	for _, group := range visible {
		if name, ok := targets[group]; ok {
			checks[group] = &GroupCandyCheck{Model: name, RecentEvents: []CandyEvent{}}
		}
	}
	if len(checks) == 0 {
		return nil
	}
	rounds, err := recentCandyRounds(now)
	if err != nil {
		for _, check := range checks {
			check.Unavailable = true
		}
		return checks
	}
	for group, check := range checks {
		for _, samples := range rounds {
			sample, ok := samples[group]
			if !ok || sample.Model != check.Model || sample.CheckedAt <= 0 || sample.CheckedAt > now.Unix() {
				continue
			}
			if sample.ProbeID == "" && sample.Answer != "" {
				sample.Status = ClassifyCandyAnswer(sample.Answer)
				sample.Reason = ""
			}
			check.RecentEvents = append(check.RecentEvents, CandyEvent{ProbeID: sample.ProbeID, Timestamp: sample.CheckedAt, Status: sample.Status, Answer: sample.Answer, Reason: sample.Reason})
		}
		slices.Reverse(check.RecentEvents)
	}
	return checks
}

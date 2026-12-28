package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityDetectionHistoryFrozenAndScoped(t *testing.T) {
	check := &GroupCandyCheck{Model: "gpt-5", RecentEvents: []CandyEvent{{Timestamp: 1}, {Timestamp: 80, ProbeID: "probe-61", Status: CandyPassed}}}
	checks := map[string]*GroupCandyCheck{"default": check}
	quality := map[string]*GroupQuality{"default": {GroupUID: "uid"}}
	var probes []model.QualityProbe
	for i := 61; i >= 1; i-- {
		probes = append(probes, model.QualityProbe{GroupUID: "uid", GroupKey: "default", CheckedAtMS: int64(i)*1000 + 12, Model: "gpt-5", Answer: "21", Status: CandyDegraded, ProbeID: fmt.Sprintf("probe-%d", i)})
	}
	for _, p := range []model.QualityProbe{{GroupUID: "other", GroupKey: "default", Model: "gpt-5"}, {GroupUID: "uid", GroupKey: "hidden", Model: "gpt-5"}, {GroupUID: "uid", GroupKey: "default", Model: "gpt-6"}} {
		p.CheckedAtMS = 90000
		probes = append(probes, p)
	}
	mergeQualityHistory(checks, quality, probes)
	require.Len(t, check.RecentEvents, 60)
	assert.Equal(t, "probe-2", check.RecentEvents[0].ProbeID)
	assert.Equal(t, "probe-61", check.RecentEvents[59].ProbeID)
	assert.Equal(t, CandyDegraded, check.RecentEvents[59].Status)
	assert.EqualValues(t, 61012, check.RecentEvents[59].CheckedAtMS)
}

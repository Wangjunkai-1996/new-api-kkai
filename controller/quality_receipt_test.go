package controller

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQualityReceiptDayBoundary(t *testing.T) {
	midnight := time.Date(2027, 1, 1, 16, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now      time.Time
		from, to string
	}{
		{midnight.Add(-time.Millisecond), "2026-12-03", "2027-01-01"},
		{midnight, "2026-12-04", "2027-01-02"},
	} {
		f, page, err := qualityCreditQuery("destination=membership", tc.now)
		require.NoError(t, err)
		assert.Equal(t, tc.from, f.FromDay)
		assert.Equal(t, tc.to, f.ToDay)
		assert.Equal(t, 1, page.Page)
		assert.Equal(t, 20, page.PageSize)
	}
}

package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Amounts already credited describe only this batch. Outstanding work is
// scoped to the original consumption day and can be resolved by a later batch.
type QualityBatchView struct {
	QualityBatch
	CreditedUsers   int64 `json:"credited_users"`
	DayPendingQuota int64 `json:"day_pending_quota,string"`
	DayReviewCount  int64 `json:"day_review_count"`
}

func qualityBatchRead(db, q *gorm.DB, id string, page *common.PageInfo) (any, error) {
	var rows []QualityBatch
	if id != "" {
		var row QualityBatch
		if err := q.Take(&row, "batch_id=?", id).Error; err != nil {
			return nil, err
		}
		rows = []QualityBatch{row}
	} else {
		var err error
		rows, err = qualityPage[QualityBatch](q.Model(&QualityBatch{}).Order("delivery_day DESC,day DESC"), page)
		if err != nil {
			return nil, err
		}
	}
	views := make([]QualityBatchView, len(rows))
	page.Items = views
	if len(rows) == 0 {
		return page, nil
	}
	ids, days := make([]string, len(rows)), make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.BatchID
		days[i] = row.Day
	}
	type daySummary struct {
		Day              string
		Pending, Reviews int64
	}
	var stats []daySummary
	if err := db.Model(&QualityRefundItem{}).Where("tenant_id=0 AND day IN ? AND state IN ?", days, []string{"pending", "review", "awaiting_charge"}).Select("day,SUM(pending_quota) AS pending,SUM(CASE WHEN state='review' THEN 1 ELSE 0 END) AS reviews").Group("day").Scan(&stats).Error; err != nil {
		return nil, err
	}
	var credited []struct {
		BatchID string
		Payers  int64
	}
	if err := db.Model(&QualityCredit{}).Where("tenant_id=0 AND batch_id IN ?", ids).Select("batch_id,COUNT(DISTINCT user_id) AS payers").Group("batch_id").Scan(&credited).Error; err != nil {
		return nil, err
	}
	outstanding := map[string]daySummary{}
	for _, s := range stats {
		outstanding[s.Day] = s
	}
	users := map[string]int64{}
	for _, c := range credited {
		users[c.BatchID] = c.Payers
	}
	for i, row := range rows {
		s := outstanding[row.Day]
		views[i] = QualityBatchView{QualityBatch: row, CreditedUsers: users[row.BatchID], DayPendingQuota: s.Pending, DayReviewCount: s.Reviews}
	}
	if id != "" {
		return views[0], nil
	}
	return page, nil
}

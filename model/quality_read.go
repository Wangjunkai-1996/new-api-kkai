package model

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// QualityReader is scoped by the authenticated platform session. All resource
// identifiers are resolved inside this scope, including child allocations.
type QualityReader struct {
	DB      *gorm.DB
	UserID  int
	Visible map[string]string
}
type QualityFilter struct {
	FromDay, ToDay, Day, GroupUID, EventID, RequestID, StatementID, ChargeID, State string
}
type QualityChargeView struct {
	QualityRefundItem
	RequestID          string          `json:"request_id"`
	Model              string          `json:"model"`
	Source             string          `json:"source"`
	GroupKey           string          `json:"group_key,omitempty"`
	GroupUID           string          `gorm:"column:group_uid" json:"group_uid,omitempty"`
	ChargedQuota       *int64          `json:"charged_quota"`
	OtherRefundedQuota int64           `json:"other_refunded_quota"`
	RefundedQuota      int64           `json:"refunded_quota"`
	NetQuota           *int64          `gorm:"-" json:"net_quota"`
	KeyReviewReason    string          `json:"key_review_reason,omitempty"`
	Credits            []QualityCredit `gorm:"-" json:"credits"`
	Event              *QualityEvent   `gorm:"-" json:"event,omitempty"`
}

type QualityStatementView struct {
	QualityStatement
	PendingQuota        int64             `json:"pending_quota,string"`
	RefundedQuota       int64             `json:"refunded_quota,string"`
	CreditedCount       int64             `json:"credited_count"`
	ReviewCount         int64             `json:"review_count"`
	LastCreditedAtMS    int64             `gorm:"column:last_credited_at_ms" json:"last_credited_at_ms"`
	Destinations        map[string]string `gorm:"-" json:"destinations"`
	EventIDs            []string          `gorm:"-" json:"event_ids"`
	SupplementalBatches []string          `gorm:"-" json:"supplemental_batches"`
}

func qualityPage[T any](q *gorm.DB, page *common.PageInfo) ([]T, error) {
	var count int64
	if err := q.Session(&gorm.Session{}).Count(&count).Error; err != nil {
		return nil, err
	}
	page.Total = int(count)
	rows := make([]T, 0)
	if err := q.Offset(page.GetStartIdx()).Limit(page.PageSize).Find(&rows).Error; err != nil {
		return nil, err
	}
	page.Items = rows
	return rows, nil
}

func (r QualityReader) charges() *gorm.DB {
	return r.DB.Table("quality_refund_items i").Joins("JOIN quality_charges c ON c.charge_id=i.charge_id AND c.tenant_id=i.tenant_id AND c.user_id=i.user_id").Where("i.tenant_id=0 AND i.user_id=?", r.UserID)
}

func (r QualityReader) Charges(f QualityFilter, page *common.PageInfo) ([]QualityChargeView, error) {
	q := r.charges()
	for col, v := range map[string]string{"i.statement_id": f.StatementID, "i.day": f.Day, "c.group_uid": f.GroupUID, "i.event_id": f.EventID, "c.request_id": f.RequestID, "i.state": f.State, "i.charge_id": f.ChargeID} {
		if v != "" {
			q = q.Where(col+"=?", v)
		}
	}
	if f.FromDay != "" {
		q = q.Where("i.day BETWEEN ? AND ?", f.FromDay, f.ToDay)
	}
	if f.GroupUID != "" || f.EventID != "" {
		keys := make([]string, 0, len(r.Visible))
		for k := range r.Visible {
			keys = append(keys, k)
		}
		q = q.Where("c.group_key IN ?", keys)
	}
	rows, err := qualityPage[QualityChargeView](q.Select("i.*, c.request_id,c.model,c.source,c.group_key,c.group_uid,c.charged_quota,c.other_refunded_quota,c.refunded_quota,c.key_review_reason").Order("i.sent_at_ms DESC,i.charge_id DESC"), page)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*QualityChargeView, len(rows))
	ids := make([]string, 0, len(rows))
	for i := range rows {
		v := &rows[i]
		if _, ok := r.Visible[v.GroupKey]; !ok {
			v.GroupKey = ""
			v.GroupUID = ""
			v.EventID = ""
		}
		if v.State == "awaiting_charge" || (v.Reason == "non_gpt" && v.ChargedQuota != nil && *v.ChargedQuota == 0) {
			v.ChargedQuota = nil
		} else if v.ChargedQuota != nil && v.OtherRefundedQuota >= 0 && v.RefundedQuota >= 0 && *v.ChargedQuota >= v.OtherRefundedQuota && *v.ChargedQuota-v.OtherRefundedQuota >= v.RefundedQuota {
			net := *v.ChargedQuota - v.OtherRefundedQuota - v.RefundedQuota
			v.NetQuota = &net
		}
		v.Credits = []QualityCredit{}
		byID[v.ChargeID] = v
		ids = append(ids, v.ChargeID)
	}
	if len(ids) > 0 {
		var credits []QualityCredit
		if err := r.DB.Where("tenant_id=0 AND user_id=? AND charge_id IN ?", r.UserID, ids).Order("credited_at_ms,credit_id").Find(&credits).Error; err != nil {
			return nil, err
		}
		for _, c := range credits {
			if v := byID[c.ChargeID]; v != nil {
				v.Credits = append(v.Credits, c)
			}
		}
	}
	if f.ChargeID != "" && len(rows) == 1 && rows[0].EventID != "" {
		var e QualityEvent
		err := r.DB.Take(&e, "tenant_id=0 AND event_id=? AND group_uid=?", rows[0].EventID, rows[0].GroupUID).Error
		if err == nil {
			rows[0].Event = &e
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return rows, nil
}

func (r QualityReader) Statements(f QualityFilter, page *common.PageInfo) ([]QualityStatementView, error) {
	q := r.DB.Model(&QualityStatement{}).Where("tenant_id=0 AND user_id=? AND state<>?", r.UserID, "excluded")
	if f.Day != "" {
		q = q.Where("day=?", f.Day)
	}
	if f.StatementID != "" {
		q = q.Where("statement_id=?", f.StatementID)
	}
	if f.State != "" {
		q = q.Where("state=?", f.State)
	}
	if f.FromDay != "" {
		q = q.Where("day BETWEEN ? AND ?", f.FromDay, f.ToDay)
	}
	base, err := qualityPage[QualityStatement](q.Order("day DESC,statement_id"), page)
	if err != nil {
		return nil, err
	}
	rows := make([]QualityStatementView, len(base))
	page.Items = rows
	if len(base) == 0 {
		return rows, nil
	}
	ids := make([]string, 0, len(base))
	byID := map[string]*QualityStatementView{}
	for i, s := range base {
		rows[i] = QualityStatementView{QualityStatement: s, EventIDs: []string{}, SupplementalBatches: []string{}, Destinations: map[string]string{"wallet": "0", "membership": "0", "subscription": "0"}}
		byID[s.StatementID] = &rows[i]
		ids = append(ids, s.StatementID)
	}
	var sums []struct {
		StatementID                       string
		Pending, Credited, Reviews, Total int64
	}
	if err = r.charges().Where("i.statement_id IN ?", ids).Select("i.statement_id,SUM(i.pending_quota) AS pending,SUM(c.refunded_quota) AS total,SUM(CASE WHEN i.state='credited' THEN 1 ELSE 0 END) AS credited,SUM(CASE WHEN i.state='review' THEN 1 ELSE 0 END) AS reviews").Group("i.statement_id").Scan(&sums).Error; err != nil {
		return nil, err
	}
	for _, s := range sums {
		row := byID[s.StatementID]
		row.PendingQuota = s.Pending
		row.RefundedQuota = s.Total
		row.CreditedCount = s.Credited
		row.ReviewCount = s.Reviews
	}
	var dest []struct {
		StatementID, Destination string
		Total, Latest            int64
	}
	if err = r.DB.Table("quality_credits a").Joins("JOIN quality_refund_items i ON a.item_id=i.item_id AND a.tenant_id=i.tenant_id AND a.user_id=i.user_id").Where("a.tenant_id=0 AND a.user_id=? AND i.statement_id IN ?", r.UserID, ids).Select("i.statement_id,a.destination,SUM(a.quota) AS total,MAX(a.credited_at_ms) AS latest").Group("i.statement_id,a.destination").Scan(&dest).Error; err != nil {
		return nil, err
	}
	for _, v := range dest {
		s := byID[v.StatementID]
		s.Destinations[v.Destination] = strconv.FormatInt(v.Total, 10)
		s.LastCreditedAtMS = max(s.LastCreditedAtMS, v.Latest)
	}
	if f.StatementID != "" {
		var events []struct{ GroupKey, EventID string }
		if err = r.charges().Where("i.statement_id=? AND i.event_id<>''", f.StatementID).Distinct("c.group_key", "i.event_id").Scan(&events).Error; err != nil {
			return nil, err
		}
		for _, v := range events {
			if _, ok := r.Visible[v.GroupKey]; ok {
				rows[0].EventIDs = append(rows[0].EventIDs, v.EventID)
			}
		}
		var batches []string
		if err = r.DB.Table("quality_refund_items i").Joins("JOIN quality_batches b ON b.batch_id=i.batch_id AND b.tenant_id=i.tenant_id").Where("i.tenant_id=0 AND i.user_id=? AND i.statement_id=?", r.UserID, f.StatementID).Group("b.batch_id,b.delivery_day").Order("b.delivery_day").Pluck("b.batch_id", &batches).Error; err != nil {
			return nil, err
		}
		if len(batches) > 1 {
			rows[0].SupplementalBatches = batches[1:]
		}
	}
	return rows, nil
}

type QualityProbeView struct {
	QualityProbe
	Event       *QualityEvent `json:"event,omitempty"`
	StatementID string        `json:"statement_id,omitempty"`
}

func (r QualityReader) Probe(id string) (*QualityProbeView, error) {
	var v QualityProbeView
	if err := r.DB.Take(&v.QualityProbe, "tenant_id=0 AND probe_id=? AND state=?", id, "completed").Error; err != nil {
		return nil, err
	}
	if _, ok := r.Visible[v.GroupKey]; !ok {
		return nil, gorm.ErrRecordNotFound
	}
	if v.EventID != "" {
		var ev QualityEvent
		if err := r.DB.Take(&ev, "tenant_id=0 AND group_uid=? AND event_id=?", v.GroupUID, v.EventID).Error; err != nil {
			return nil, err
		}
		v.Event = &ev
		if err := r.DB.Model(&QualityRefundItem{}).Where("tenant_id=0 AND user_id=? AND event_id=? AND statement_id<>''", r.UserID, v.EventID).Order("day DESC").Limit(1).Pluck("statement_id", &v.StatementID).Error; err != nil {
			return nil, err
		}
	}
	return &v, nil
}

func (r QualityReader) Notifications(page *common.PageInfo) (int64, error) {
	q := r.DB.Model(&QualityNotification{}).Where("tenant_id=0 AND user_id=?", r.UserID)
	var unread int64
	if err := q.Session(&gorm.Session{}).Where("read_revision < revision").Count(&unread).Error; err != nil {
		return 0, err
	}
	rows, err := qualityPage[QualityNoticeView](q.Order("delivery_day DESC"), page)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return unread, nil
	}
	ids := make([]string, 0, len(rows))
	byID := map[string]*QualityNoticeView{}
	for i, n := range rows {
		ids = append(ids, n.ID)
		byID[n.ID] = &rows[i]
	}
	var links []struct {
		NotificationID, StatementID string
		Reviews                     int64
	}
	if err = r.DB.Table("(?) AS o", r.DB.Model(&QualityOutbox{}).Where("tenant_id=0 AND user_id=? AND notification_id IN ?", r.UserID, ids).Distinct("notification_id", "statement_id")).Joins("JOIN quality_refund_items i ON i.statement_id=o.statement_id AND i.tenant_id=0 AND i.user_id=?", r.UserID).Select("o.notification_id,o.statement_id,SUM(CASE WHEN i.state='review' THEN 1 ELSE 0 END) AS reviews").Group("o.notification_id,o.statement_id").Order("o.notification_id,o.statement_id").Scan(&links).Error; err != nil {
		return 0, err
	}
	for _, v := range links {
		n := byID[v.NotificationID]
		n.StatementIDs = append(n.StatementIDs, v.StatementID)
		n.ReviewCount += v.Reviews
	}
	return unread, nil
}
func (r QualityReader) MarkRead(id string, version int64) error {
	result := r.DB.Model(&QualityNotification{}).Where("tenant_id=0 AND user_id=? AND id=? AND revision=?", r.UserID, id, version).UpdateColumn("read_revision", version)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.Error
	}
	var row QualityNotification
	if err := r.DB.Take(&row, "tenant_id=0 AND user_id=? AND id=?", r.UserID, id).Error; err != nil {
		return err
	}
	if row.ReadRevision == version && row.Revision == version {
		return nil
	}
	return ErrQualityConflict
}

type QualityLogRef struct {
	ChargeID      string `json:"charge_id,omitempty"`
	StatementID   string `json:"statement_id,omitempty"`
	State         string `json:"state"`
	RefundedQuota int64  `json:"refunded_quota"`
	RequestID     string `json:"-"`
}

func AttachQualityLogRefs(db *gorm.DB, user int, logs []*Log) error {
	var ids []string
	for _, l := range logs {
		if l != nil && l.Type == LogTypeConsume && l.RequestId != "" && l.TenantID == 0 {
			ids = append(ids, l.RequestId)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	r := QualityReader{DB: db, UserID: user}
	var refs []QualityLogRef
	if err := r.charges().Where("c.request_id IN ?", ids).Select("i.charge_id,i.statement_id,i.state,c.refunded_quota,c.request_id").Scan(&refs).Error; err != nil {
		return err
	}
	byID := map[string]*QualityLogRef{}
	for i, v := range refs {
		if byID[v.RequestID] != nil {
			byID[v.RequestID] = &QualityLogRef{State: "review"}
		} else {
			byID[v.RequestID] = &refs[i]
		}
	}
	for _, l := range logs {
		if l != nil && l.Type == LogTypeConsume && l.TenantID == 0 {
			l.QualityRef = byID[l.RequestId]
		}
	}
	return nil
}

func QualityDateRange(from, to string, now time.Time) (string, string, error) {
	if from == "" && to == "" {
		d := now.In(QualityZone)
		return d.AddDate(0, 0, -29).Format(time.DateOnly), d.Format(time.DateOnly), nil
	}
	a, e1 := time.Parse(time.DateOnly, from)
	b, e2 := time.Parse(time.DateOnly, to)
	if e1 != nil || e2 != nil || b.Before(a) || b.Sub(a) > 30*24*time.Hour {
		return "", "", ErrQualityInvalid
	}
	return from, to, nil
}

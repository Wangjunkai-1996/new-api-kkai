package model

import (
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type QualityCreditFilter struct {
	NotificationID   string
	ExpectedRevision int64
	Destination      string
	FromDay, ToDay   string
	fromMS, untilMS  int64
}

type QualityCreditItem struct {
	ChargeID           string              `json:"charge_id"`
	StatementID        string              `json:"statement_id"`
	Day                string              `json:"day"`
	DeliveryDay        string              `json:"delivery_day"`
	Source             string              `json:"source"`
	Model              string              `json:"model"`
	RequestID          string              `json:"request_id"`
	SentAtMS           int64               `json:"sent_at_ms" gorm:"column:sent_at_ms"`
	ChargedQuota       int64               `json:"charged_quota,string"`
	OtherRefundedQuota int64               `json:"other_refunded_quota,string"`
	RefundedQuota      int64               `json:"refunded_quota,string"`
	NetQuota           int64               `json:"net_quota,string" gorm:"-"`
	Credits            []QualityCreditPart `json:"credits" gorm:"-"`
}

type QualityCreditPart struct {
	ChargeID     string `json:"-"`
	CreditID     string `json:"credit_id"`
	Destination  string `json:"destination"`
	Quota        int64  `json:"quota,string"`
	CreditedAtMS int64  `json:"credited_at_ms" gorm:"column:credited_at_ms"`
}

// These predicates are shared by reconciliation and the page query. In
// particular, a posting that has not been delivered is only in the ledger.
func (r QualityReader) notificationOutbox(id string) *gorm.DB {
	return r.DB.Table("quality_outboxes o").
		Where("o.tenant_id=0 AND o.user_id=? AND o.notification_id=?", r.UserID, id)
}

func (r QualityReader) destinationCredits(f QualityCreditFilter) *gorm.DB {
	return r.DB.Table("quality_credits m").
		Where("m.tenant_id=0 AND m.user_id=? AND m.destination=?", r.UserID, f.Destination).
		Where("m.credited_at_ms>=? AND m.credited_at_ms<?", f.fromMS, f.untilMS)
}

// Build one row per original debit. LEFT JOIN and the invalid flag preserve
// dangling allocations and undeliverable outboxes until reconciliation.
func (r QualityReader) creditRows(f QualityCreditFilter) *gorm.DB {
	q := r.DB.Table("quality_credits a").Where("a.tenant_id=0 AND a.user_id=?", r.UserID)
	validDelivery, needsReview := "", "0"
	if f.NotificationID != "" {
		reviews := r.DB.Table("quality_refund_items").Distinct("statement_id").
			Where("tenant_id=0 AND user_id=? AND state='review' AND statement_id<>''", r.UserID)
		q = r.notificationOutbox(f.NotificationID).
			Joins("LEFT JOIN quality_credits a ON a.tenant_id=o.tenant_id AND a.user_id=o.user_id AND a.charge_id=o.charge_id").
			Joins("LEFT JOIN (?) d ON d.statement_id=o.statement_id", reviews)
		validDelivery = ` AND o.pending=FALSE AND o.delivery_day=b.delivery_day AND o.statement_id=i.statement_id AND o.quota=c.refunded_quota`
		needsReview = `MAX(CASE WHEN c.state='settled' AND c.other_refunded_quota=0 AND c.key_review_reason=''
			AND d.statement_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM quality_reviews r WHERE r.tenant_id=c.tenant_id AND r.group_uid=c.group_uid
				AND r.state='open' AND (r.charge_id=c.charge_id OR (r.charge_id='' AND r.reason<>'model_unresolved'
				AND r.start_at_ms<=c.sent_at_ms AND (r.end_at_ms=0 OR r.end_at_ms>c.sent_at_ms))))
			THEN 0 ELSE 1 END)`
	} else if f.Destination != "" {
		// Select the matching charges before clipping their visible allocations.
		// An invalid subscription sibling must not yield an apparently valid wallet credit.
		q = q.Where("a.charge_id IN (?)", r.destinationCredits(f).Select("m.charge_id"))
	}

	return q.Joins(`LEFT JOIN quality_refund_items i ON i.tenant_id=a.tenant_id AND i.user_id=a.user_id
			AND i.charge_id=a.charge_id AND i.item_id=a.item_id AND i.batch_id=a.batch_id`).
		Joins("LEFT JOIN quality_charges c ON c.tenant_id=a.tenant_id AND c.user_id=a.user_id AND c.charge_id=a.charge_id").
		Joins("LEFT JOIN quality_statements s ON s.tenant_id=i.tenant_id AND s.user_id=i.user_id AND s.statement_id=i.statement_id AND s.day=i.day").
		Joins("LEFT JOIN quality_batches b ON b.tenant_id=a.tenant_id AND b.batch_id=a.batch_id AND b.day=i.day").
		Select(`a.charge_id, i.day, i.statement_id, b.delivery_day, c.sent_at_ms,
			MIN(a.credited_at_ms) AS first_ms, MAX(a.credited_at_ms) AS last_ms,
			SUM(CASE WHEN a.destination='wallet' THEN a.quota ELSE 0 END) AS wallet,
			SUM(CASE WHEN a.destination='membership' THEN a.quota ELSE 0 END) AS membership,
			SUM(CASE WHEN a.destination='subscription' THEN a.quota ELSE 0 END) AS subscription,
			`+needsReview+` AS needs_review,
			CASE WHEN SUM(a.quota)=MAX(c.refunded_quota) AND MIN(CASE WHEN
				a.credit_id<>'' AND a.item_id<>'' AND a.batch_id<>'' AND a.charge_id<>'' AND a.quota>0
				AND a.credited_at_ms>0 AND c.gpt=TRUE AND c.source IN ('wallet','membership','subscription')
				AND (a.destination='wallet' OR a.destination=c.source)
				AND i.state='credited' AND i.pending_quota=0 AND i.sent_at_ms=c.sent_at_ms
				AND s.statement_id<>'' AND s.state IN ('credited','partial') AND b.delivery_day<>''
				AND c.state IN ('settled','review') AND c.charged_quota BETWEEN 1 AND ?
				AND c.other_refunded_quota BETWEEN 0 AND c.charged_quota
				AND c.charged_quota-c.other_refunded_quota=c.refunded_quota`+validDelivery+`
				THEN 1 ELSE 0 END)=1 THEN 0 ELSE 1 END AS invalid`, math.MaxInt32).
		Group("a.charge_id,i.day,i.statement_id,b.delivery_day,c.sent_at_ms")
}

type qualityCreditSummary struct {
	QualityCreditTotal
	QualityDestinations
	LastMS           int64
	Day, StatementID string
	FullRefund       bool
}

// Summarize in the database, checking only the extrema of each day in Go.
// A group whose earliest and latest times both lie on that day cannot span midnight.
func (r QualityReader) creditTotals(f QualityCreditFilter) (qualityCreditSummary, error) {
	out := qualityCreditSummary{FullRefund: true}
	rows, err := r.DB.Table("(?) q", r.creditRows(f)).
		Select(`q.day, q.statement_id, q.delivery_day, COUNT(*), SUM(q.wallet), SUM(q.membership), SUM(q.subscription),
			MIN(q.sent_at_ms), MAX(q.sent_at_ms), MIN(q.first_ms), MAX(q.last_ms), MAX(q.needs_review), MAX(q.invalid)`).
		Group("q.day,q.statement_id,q.delivery_day").Rows()
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var day, statementID, deliveryDay string
		var count, wallet, member, subscription, firstSent, lastSent, first, last int64
		var review, invalid int
		if err := rows.Scan(&day, &statementID, &deliveryDay, &count, &wallet, &member, &subscription, &firstSent, &lastSent, &first, &last, &review, &invalid); err != nil {
			return out, err
		}
		if invalid != 0 || firstSent <= 0 || lastSent > qualitySafeInteger || first <= 0 || last > qualitySafeInteger ||
			QualityDay(firstSent) != day || QualityDay(lastSent) != day || QualityDay(first) != deliveryDay || QualityDay(last) != deliveryDay ||
			f.FromDay != "" && (deliveryDay < f.FromDay || deliveryDay > f.ToDay) || count > qualitySafeInteger-out.CreditedCount {
			return out, ErrQualityReview
		}
		if out.CreditedCount == 0 {
			out.Day, out.StatementID = day, statementID
		} else if out.StatementID != statementID {
			out.Day, out.StatementID = "", ""
		}
		for _, n := range []int64{wallet, member, subscription} {
			if n < 0 || n > math.MaxInt64-out.CreditedQuota {
				return out, ErrQualityReview
			}
			out.CreditedQuota += n
		}
		out.Wallet += wallet
		out.Membership += member
		out.Subscription += subscription
		out.CreditedCount += count
		out.LastMS = max(out.LastMS, last)
		out.FullRefund = out.FullRefund && review == 0
	}
	return out, rows.Err()
}

func (r QualityReader) notificationReceipt(n QualityNotification) (*QualityReceipt, error) {
	if n.ID == "" || n.CreditedQuota <= 0 || n.ReadRevision < 0 || n.ReadRevision > n.Revision || n.Revision <= 0 {
		return nil, ErrQualityReview
	}
	totals, err := r.creditTotals(QualityCreditFilter{NotificationID: n.ID, FromDay: n.DeliveryDay, ToDay: n.DeliveryDay})
	if err != nil {
		return nil, err
	}
	if totals.CreditedQuota != n.CreditedQuota || totals.CreditedCount == 0 {
		return nil, ErrQualityReview
	}
	v := &QualityReceipt{QualityNotification: n, CreditedCount: totals.CreditedCount, Destinations: totals.QualityDestinations, LastCreditedAtMS: totals.LastMS, FullRefund: totals.FullRefund}
	if totals.StatementID != "" {
		v.StatementID, v.Day = &totals.StatementID, &totals.Day
	}
	return v, nil
}

func (r QualityReader) Credits(f QualityCreditFilter, page *common.PageInfo) error {
	if page == nil || page.Page < 1 || page.Page > 1000000 || page.PageSize < 1 || page.PageSize > 100 {
		return ErrQualityInvalid
	}
	if f.Destination != "" {
		from, e1 := time.ParseInLocation(time.DateOnly, f.FromDay, QualityZone)
		to, e2 := time.ParseInLocation(time.DateOnly, f.ToDay, QualityZone)
		if e1 != nil || e2 != nil || to.Before(from) || to.Sub(from) > 30*24*time.Hour || f.NotificationID != "" {
			return ErrQualityInvalid
		}
		f.fromMS, f.untilMS = from.UnixMilli(), to.AddDate(0, 0, 1).UnixMilli()
	} else if f.NotificationID == "" || f.ExpectedRevision <= 0 || f.FromDay != f.ToDay {
		return ErrQualityInvalid
	}
	return r.receiptSnapshot(func(r QualityReader) error {
		// After validating the entire scope, use its unique debit ids to
		// fetch a page without re-running all joins and sums on each row.
		q := r.charges().Joins("JOIN quality_batches b ON b.tenant_id=i.tenant_id AND b.batch_id=i.batch_id AND b.day=i.day").
			Where("i.state='credited'")
		var count int64
		if f.NotificationID != "" {
			var n QualityNotification
			if err := r.DB.Take(&n, "tenant_id=0 AND user_id=? AND id=? AND delivery_day=?", r.UserID, f.NotificationID, f.FromDay).Error; err != nil {
				return err
			}
			if n.Revision != f.ExpectedRevision {
				return ErrQualityConflict
			}
			receipt, err := r.notificationReceipt(n)
			if err != nil {
				return err
			}
			count = receipt.CreditedCount
			delivered := r.notificationOutbox(f.NotificationID).Select("o.charge_id").
				Where("o.pending=FALSE AND o.delivery_day=?", n.DeliveryDay)
			q = q.Where("i.charge_id IN (?)", delivered).Order("i.sent_at_ms DESC,i.charge_id DESC")
		} else {
			totals, err := r.creditTotals(f)
			if err != nil {
				return err
			}
			count = totals.CreditedCount
			latest := r.destinationCredits(f).Select("m.charge_id,MAX(m.credited_at_ms) AS matched_ms").Group("m.charge_id")
			q = q.Joins("JOIN (?) d ON d.charge_id=i.charge_id", latest).Order("d.matched_ms DESC,i.charge_id DESC")
		}

		items := make([]QualityCreditItem, 0, page.PageSize)
		page.Total = int(count)
		if page.GetStartIdx() >= page.Total {
			page.Items = items
			return nil
		}
		if err := q.Select(`i.charge_id,i.statement_id,i.day,b.delivery_day,i.sent_at_ms,c.source,c.model,c.request_id,
				c.charged_quota,c.other_refunded_quota,c.refunded_quota`).
			Limit(page.PageSize).Offset(page.GetStartIdx()).Scan(&items).Error; err != nil {
			return err
		}
		if len(items) != min(page.PageSize, page.Total-page.GetStartIdx()) {
			return ErrQualityReview
		}
		ids := make([]string, 0, len(items))
		byID := make(map[string]*QualityCreditItem, len(items))
		for i := range items {
			item := &items[i]
			item.NetQuota = item.ChargedQuota - item.OtherRefundedQuota - item.RefundedQuota
			ids = append(ids, item.ChargeID)
			byID[item.ChargeID] = item
		}
		parts := r.DB.Table("quality_credits").Select("charge_id,credit_id,destination,quota,credited_at_ms").
			Where("tenant_id=0 AND user_id=? AND charge_id IN ?", r.UserID, ids)
		if f.Destination != "" {
			parts = parts.Where("destination=?", f.Destination)
		}
		var credits []QualityCreditPart
		if err := parts.Order("credited_at_ms,credit_id").Scan(&credits).Error; err != nil {
			return err
		}
		for _, part := range credits {
			item := byID[part.ChargeID]
			if item == nil {
				return ErrQualityReview
			}
			item.Credits = append(item.Credits, part)
		}
		for _, item := range items {
			if len(item.Credits) == 0 {
				return ErrQualityReview
			}
		}
		page.Items = items
		return nil
	})
}

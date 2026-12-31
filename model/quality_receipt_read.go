package model

import (
	"database/sql"
	"math"
	"time"

	"github.com/QuantumNous/new-api/setting"
	"gorm.io/gorm"
)

const qualitySafeInteger = 1<<53 - 1

type QualityOverview struct {
	AsOfMS           int64              `json:"as_of_ms"`
	CoverageActive   bool               `json:"coverage_active"`
	SettlementPaused bool               `json:"settlement_paused"`
	SettlementTime   string             `json:"settlement_time"`
	Lifetime         QualityCreditTotal `json:"lifetime"`
	UnreadCount      int64              `json:"unread_count"`
	ReviewCount      int64              `json:"review_count"`
	Receipt          *QualityReceipt    `json:"receipt"`
	Pending          *QualityPending    `json:"pending"`
}

type QualityCreditTotal struct {
	CreditedQuota int64 `json:"credited_quota,string"`
	CreditedCount int64 `json:"credited_count"`
}

type QualityReceipt struct {
	QualityNotification
	CreditedCount    int64               `json:"credited_count"`
	Destinations     QualityDestinations `json:"destinations"`
	LastCreditedAtMS int64               `json:"last_credited_at_ms"`
	Day              *string             `json:"day"`
	StatementID      *string             `json:"statement_id"`
	FullRefund       bool                `json:"full_refund"`
}

type QualityDestinations struct {
	Wallet       int64 `json:"wallet,string"`
	Membership   int64 `json:"membership,string"`
	Subscription int64 `json:"subscription,string"`
}

type QualityPending struct {
	Day          string `json:"day"`
	StatementID  string `json:"statement_id"`
	DueAtMS      int64  `json:"due_at_ms" gorm:"column:due_at_ms"`
	PendingQuota int64  `json:"pending_quota,string"`
	PendingCount int64  `json:"pending_count"`
}

// The notification, its outboxes and its allocations must come from the same
// committed snapshot, even when another delivery commits during the request.
func (r QualityReader) receiptSnapshot(read func(QualityReader) error) error {
	if r.UserID <= 0 {
		return ErrQualityReview
	}
	return r.DB.Transaction(func(tx *gorm.DB) error {
		r.DB = tx
		return read(r)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

func (r QualityReader) Overview() (*QualityOverview, error) {
	var v QualityOverview
	err := r.receiptSnapshot(func(r QualityReader) error {
		v.AsOfMS = r.DB.NowFunc().UnixMilli()
		if v.AsOfMS <= 0 || v.AsOfMS > qualitySafeInteger {
			return ErrQualityReview
		}
		var cfg QualitySettings
		if err := r.DB.Take(&cfg, "tenant_id=0").Error; err != nil {
			return ErrQualityReview
		}
		if _, err := time.Parse("15:04", cfg.SettlementTime); err != nil || len(cfg.SettlementTime) != 5 {
			return ErrQualityReview
		}
		trial, err := qualityTrialTx(r.DB, cfg)
		if err != nil {
			// A broken trial is not a stale revision supplied by the viewer.
			return ErrQualityReview
		}
		v.SettlementTime = cfg.SettlementTime
		v.SettlementPaused = cfg.Paused || qualityMaintenance() || trial != nil

		groups := make([]string, 0, len(r.Visible))
		for key := range r.Visible {
			if !setting.IsAutoGroup(key) {
				groups = append(groups, key)
			}
		}
		if len(groups) != 0 {
			var policies []QualityPolicy
			if err := r.DB.Select("group_key, model").Where("tenant_id=0 AND version_slot=0 AND group_key IN ? AND mode IN ('covered','closing') AND effective_at_ms<=?", groups, v.AsOfMS).Find(&policies).Error; err != nil {
				return err
			}
			active, err := ActiveQualityTargets(r.DB, policies)
			if err != nil {
				return err
			}
			v.CoverageActive = len(active) > 0
		}

		all, err := r.creditTotals(QualityCreditFilter{})
		if err != nil {
			return err
		}
		v.Lifetime = all.QualityCreditTotal
		if err := r.outstandingReceipts(&v); err != nil {
			return err
		}

		var latest []struct {
			QualityNotification
			Unread int64
		}
		if err := r.DB.Model(&QualityNotification{}).Select("*, COUNT(*) OVER () AS unread").
			Where("tenant_id=0 AND user_id=? AND read_revision<revision", r.UserID).
			Order("delivery_day DESC,id DESC").Limit(1).Find(&latest).Error; err != nil {
			return err
		}
		if len(latest) > 0 {
			v.UnreadCount = latest[0].Unread
			if v.UnreadCount > qualitySafeInteger {
				return ErrQualityReview
			}
			v.Receipt, err = r.notificationReceipt(latest[0].QualityNotification)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r QualityReader) outstandingReceipts(v *QualityOverview) error {
	var counts struct{ Paid, Reviews int64 }
	if err := r.DB.Table("quality_refund_items i").
		Joins("LEFT JOIN quality_statements s ON s.tenant_id=i.tenant_id AND s.user_id=i.user_id AND s.statement_id=i.statement_id AND s.day=i.day").
		Where("i.tenant_id=0 AND i.user_id=? AND i.state IN ('credited','review')", r.UserID).
		Select(`COUNT(CASE WHEN i.state='credited' THEN 1 END) AS paid,
			COUNT(CASE WHEN i.state='review' AND s.state<>'excluded' THEN 1 END) AS reviews`).
		Scan(&counts).Error; err != nil {
		return err
	}
	// The reverse check also catches a credited item with no allocations.
	if counts.Paid != v.Lifetime.CreditedCount || counts.Reviews > qualitySafeInteger {
		return ErrQualityReview
	}
	v.ReviewCount = counts.Reviews

	var first []struct {
		QualityPending
		Invalid int
		FirstMS int64 `gorm:"column:first_ms"`
		LastMS  int64 `gorm:"column:last_ms"`
	}
	if err := r.DB.Table("quality_refund_items i").
		Joins("LEFT JOIN quality_statements s ON s.tenant_id=i.tenant_id AND s.user_id=i.user_id AND s.statement_id=i.statement_id AND s.day=i.day").
		Joins("LEFT JOIN quality_charges c ON c.tenant_id=i.tenant_id AND c.user_id=i.user_id AND c.charge_id=i.charge_id").
		Where("i.tenant_id=0 AND i.user_id=? AND i.state='pending' AND i.pending_quota>0", r.UserID).
		Select(`i.day, i.statement_id, s.due_at_ms, COUNT(*) AS pending_count, SUM(i.pending_quota) AS pending_quota,
			MIN(i.sent_at_ms) AS first_ms, MAX(i.sent_at_ms) AS last_ms,
			MAX(CASE WHEN s.state IN ('pending','partial','review') AND c.state='settled' AND c.sent_at_ms=i.sent_at_ms
				AND c.charged_quota BETWEEN 1 AND ? AND c.other_refunded_quota BETWEEN 0 AND c.charged_quota
				AND c.refunded_quota=0 AND c.charged_quota-c.other_refunded_quota=i.pending_quota
				THEN 0 ELSE 1 END) AS invalid`, math.MaxInt32).
		Group("s.due_at_ms,i.day,i.statement_id").Order("s.due_at_ms ASC NULLS FIRST,i.day,i.statement_id").Limit(1).
		Scan(&first).Error; err != nil {
		return err
	}
	if len(first) != 0 {
		row := first[0]
		if row.Invalid != 0 || row.StatementID == "" || row.DueAtMS <= 0 || row.DueAtMS > qualitySafeInteger ||
			row.PendingCount > qualitySafeInteger || row.PendingQuota <= 0 || row.FirstMS <= 0 || row.LastMS > qualitySafeInteger ||
			QualityDay(row.FirstMS) != row.Day || QualityDay(row.LastMS) != row.Day {
			return ErrQualityReview
		}
		v.Pending = &row.QualityPending
	}
	return nil
}

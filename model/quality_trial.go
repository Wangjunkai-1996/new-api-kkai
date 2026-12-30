package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// This approval limit is independent of the worker's queue page size.
const qualityTrialLimit = 10

// A trial is a bounded resume. Keep the exact set durable across leader
// changes. The global settings row serializes its creation, use and stop.
type qualityTrial struct {
	Version     int64              `json:"version,string"`
	ExpiresAtMS int64              `json:"expires_at_ms"`
	Items       []qualityTrialItem `json:"items"`
}

type qualityTrialItem struct {
	ChargeID      string `json:"charge_id"`
	ItemID        string `json:"item_id"`
	EventID       string `json:"event_id"`
	UserID        int    `json:"user_id"`
	Quota         int64  `json:"quota"`
	PolicyVersion int64  `json:"policy_version,string"`
	SentAtMS      int64  `json:"sent_at_ms"`
}

func trialItem(item QualityRefundItem) qualityTrialItem {
	return qualityTrialItem{ChargeID: item.ChargeID, ItemID: item.ItemID, EventID: item.EventID,
		UserID: item.UserID, Quota: item.PendingQuota, PolicyVersion: item.PolicyVersion, SentAtMS: item.SentAtMS}
}

func qualityTrialTx(tx *gorm.DB, cfg QualitySettings) (*qualityTrial, error) {
	var op QualityOperation
	err := tx.Where("tenant_id=0 AND actor_id=0 AND action=? AND operation_key=?", "trial_scope", "active").Take(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var trial qualityTrial
	if common.UnmarshalJsonStr(op.Result, &trial) != nil || trial.Version != cfg.Version || cfg.Paused ||
		len(trial.Items) < 1 || len(trial.Items) > qualityTrialLimit || trial.ExpiresAtMS <= 0 {
		return nil, ErrQualityConflict
	}
	return &trial, nil
}

func startQualityTrial(tx *gorm.DB, cfg *QualitySettings, in QualityCommand, now int64) (*qualityTrial, error) {
	if !cfg.Paused || in.ExpectedVersion != cfg.Version {
		return nil, ErrQualityConflict
	}
	if len(in.ChargeIDs) == 0 || len(in.ChargeIDs) > qualityTrialLimit || in.Paused != nil || in.PromotionEnabled != nil || in.SettlementTime != "" {
		return nil, ErrQualityInvalid
	}
	if err := requireBridgeDrained(tx); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	trial := qualityTrial{Version: cfg.Version + 1, ExpiresAtMS: now + (10 * time.Minute).Milliseconds()}
	charges := make([]QualityCharge, 0, len(in.ChargeIDs))
	var dues []int64
	for _, id := range in.ChargeIDs {
		if id == "" || len(id) > 40 || strings.TrimSpace(id) != id || seen[id] {
			return nil, ErrQualityInvalid
		}
		seen[id] = true
		var item QualityRefundItem
		if err := tx.Take(&item, "tenant_id=0 AND charge_id=?", id).Error; err != nil {
			return nil, err
		}
		if id != item.ChargeID || item.State != "pending" || item.EventID == "" || item.PendingQuota <= 0 || item.hasPosting() {
			return nil, ErrQualityConflict
		}
		var c QualityCharge
		if err := tx.Take(&c, "tenant_id=0 AND charge_id=?", id).Error; err != nil {
			return nil, err
		}
		var st QualityStatement
		if err := tx.Take(&st, "tenant_id=0 AND statement_id=? AND user_id=?", item.StatementID, item.UserID).Error; err != nil {
			return nil, err
		}
		if !validQualityEvidence(c) || c.ChargeID != id || c.UserID != item.UserID ||
			c.RefundedQuota != 0 || c.ChargedQuota-c.OtherRefundedQuota != item.PendingQuota ||
			st.Day != item.Day || item.Day != QualityDay(c.SentAtMS) || c.SentAtMS != item.SentAtMS || st.DueAtMS <= 0 {
			return nil, ErrQualityConflict
		}
		if err := checkQualityCreditHistory(tx, &c, &item); err != nil {
			if errors.Is(err, ErrQualityReview) {
				return nil, ErrQualityConflict
			}
			return nil, err
		}
		charges = append(charges, c)
		dues = append(dues, st.DueAtMS)
		trial.Items = append(trial.Items, trialItem(item))
	}
	// Reject a known conflict anywhere in the scope before allowing its first
	// payment. Preview once without reserving funds. Posting still revalidates
	// each debit under the origin locks in its own transaction.
	page, err := loadQualityEvidence(tx, charges, true)
	if err != nil {
		return nil, qualityEvidenceError(err)
	}
	for i, c := range charges {
		quota, _, err := page.replay(c, now/1000)
		if err != nil && !errors.Is(err, ErrQualityReview) && !errors.Is(err, ErrQualityWalletFrozen) && !errors.Is(err, ErrQualityCoverage) {
			return nil, err
		}
		if err != nil || quota != trial.Items[i].Quota {
			return nil, ErrQualityConflict
		}
	}
	// Take policy locks only after the funding reads. Use the same event and
	// latest resolution time as the worker, including automatic rechecks.
	for i, c := range charges {
		policy, err := lockQualityPolicy(tx, c.TenantID, c.GroupUID)
		if err != nil {
			return nil, err
		}
		event, _, blocked, resolvedAt, err := policy.qualityEvidence(tx, c, now)
		if err != nil {
			return nil, err
		}
		item := trial.Items[i]
		if blocked || event == nil || event.EndAtMS <= 0 || event.EventID != item.EventID ||
			event.PolicyVersion != item.PolicyVersion || now < qualityPayAfter(dues[i], max(c.SettledAtMS, resolvedAt)) {
			return nil, ErrQualityConflict
		}
	}
	data, err := common.Marshal(trial)
	if err != nil {
		return nil, err
	}
	if err := tx.Create(&QualityOperation{Action: "trial_scope", OperationKey: "active", Result: string(data)}).Error; err != nil {
		return nil, err
	}
	cfg.Paused, cfg.Version = false, trial.Version
	return &trial, qualityChanged(tx.Model(cfg).Where("tenant_id=0").Select("paused", "version").Updates(cfg))
}

func stopQualityTrial(tx *gorm.DB, cfg *QualitySettings) error {
	if err := qualityChanged(tx.Model(&QualityOperation{}).Where("tenant_id=0 AND actor_id=0 AND action=? AND operation_key=?", "trial_scope", "active").
		Update("operation_key", fmt.Sprintf("closed:%d", cfg.Version))); err != nil {
		return err
	}
	cfg.Paused = true
	cfg.Version++
	return qualityChanged(tx.Model(cfg).Where("tenant_id=0").Select("paused", "version").Updates(cfg))
}

// Advance in the same transaction as the original credit and outbox. A
// restart can only resume from the first debit which did not commit.
func (trial *qualityTrial) advance(tx *gorm.DB, cfg *QualitySettings) error {
	if len(trial.Items) == 1 {
		return stopQualityTrial(tx, cfg)
	}
	trial.Items = trial.Items[1:]
	data, err := common.Marshal(trial)
	if err != nil {
		return err
	}
	return qualityChanged(tx.Model(&QualityOperation{}).Where("tenant_id=0 AND actor_id=0 AND action=? AND operation_key=?", "trial_scope", "active").Update("result", string(data)))
}

func (trial *qualityTrial) run(ctx context.Context, fence MembershipRecoveryLeaderFence, now int64) error {
	for _, item := range trial.Items {
		err := processQualityDebitTx(ctx, fence, item.ChargeID, now, false, true, trial.Version)
		if err != nil {
			// Stop the exact trial on a changed bill or ambiguous attempt.
			// A lost lease must never be used to advance or stop another run.
			if errors.Is(err, ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
				return err
			}
			stopErr := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := beginQualityWorkTx(tx, fence); err != nil {
					return err
				}
				var cfg QualitySettings
				if err := lockForUpdate(tx).Take(&cfg, "tenant_id=0").Error; err != nil {
					return err
				}
				if cfg.Paused || cfg.Version != trial.Version {
					return nil
				}
				return stopQualityTrial(tx, &cfg)
			})
			return errors.Join(err, stopErr)
		}
	}
	_, err := drainQualityOutbox(ctx, fence, now)
	return errors.Join(err, finishQualityBatches(DB.WithContext(ctx), fence))
}

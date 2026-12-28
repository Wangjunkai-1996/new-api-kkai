package service

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
)

type cashoutRetiredProfile struct {
	ProfileID     string `json:"profileId"`
	ProfileDigest string `json:"profileDigest"`
	CashoutID     string `json:"cashoutId"`
	UserID        int    `json:"userId"`
	OperationID   string `json:"operationId"`
}

// A tombstone contains no contact or payment data. It prevents attaching a
// different collection code to the same ID after an expired draft is removed.
func (s *CashoutAssets) retireProfile(root *os.Root, id string) error {
	return s.writeRecord(root, cashoutAssetRecord{
		ID: id, Pinned: true, Purpose: "expired", CreatedAt: s.now().UTC(), Digest: cashoutSHA256(nil),
	})
}

// Only a trusted ledger decision for an irrevocably unpaid, terminal order
// can drop its pinned profile. No projected image or payment proof is eligible.
func (s *CashoutAssets) expireUnpaidProfile(ctx context.Context, item cashoutRetiredProfile, before int64) error {
	if item.UserID <= 0 || !cashoutAssetPart.MatchString(item.CashoutID) || !cashoutAssetID.MatchString(item.ProfileID) || len(item.ProfileDigest) != 64 ||
		!cashoutAssetPart.MatchString(item.OperationID) {
		return ErrCashoutAssetConflict
	}
	return s.withRoot(ctx, true, func(root *os.Root) error {
		r, err := s.readRecord(root, item.ProfileID)
		if err != nil {
			return err
		}
		if r.Purpose == "expired" {
			return nil
		}
		if r.Purpose != CashoutCollectionQR || !r.Pinned || r.PinOperation != cashoutSHA256([]byte(item.OperationID)) || r.ActorID != item.UserID ||
			r.Digest != item.ProfileDigest || r.CreatedAt.Unix() >= before {
			return ErrCashoutAssetConflict
		}
		return s.retireProfile(root, r.ID)
	})
}

// The cursor is an optimization, never authorization. Restarts and changes of
// the job leader safely restart the pass from the beginning.
var cashoutRetentionCursor struct {
	sync.Mutex
	afterID string
}

// CashoutProfileRetentionDays applies only to terminal, unpaid profiles
// that the ledger has explicitly approved for removal.
func CashoutProfileRetentionDays() (int, error) {
	setting := strings.TrimSpace(os.Getenv("KKAI_CASHOUT_PROFILE_RETENTION_DAYS"))
	if setting == "" {
		return 30, nil
	}
	days, err := strconv.Atoi(setting)
	if err != nil || days < 1 || days > 36500 {
		return 0, ErrCashoutAssetInvalid
	}
	return days, nil
}

func RunCashoutAssetCleanup(ctx context.Context) error {
	if strings.TrimSpace(os.Getenv("KKAI_CASHOUT_ASSET_DIR")) == "" {
		return nil
	}
	s, err := NewCashoutAssets()
	if err != nil {
		return err
	}
	if _, err := s.CleanupExpired(ctx, 100); err != nil {
		return err
	}
	days, err := CashoutProfileRetentionDays()
	if err != nil {
		return err
	}
	ledger, err := NewCashoutLedger()
	if err != nil {
		return err
	}
	const limit = 50
	before := s.now().UTC().AddDate(0, 0, -days).Unix()
	cashoutRetentionCursor.Lock()
	defer cashoutRetentionCursor.Unlock()
	after := cashoutRetentionCursor.afterID
	command := CashoutCommand{
		Action:  "assets-expire",
		Payload: map[string]any{"limit": limit, "before": before, "afterId": after},
	}
	var result struct {
		Items []cashoutRetiredProfile `json:"items"`
	}
	if err := ledger.Call(ctx, command, &result); err != nil {
		return err
	}
	if result.Items == nil || len(result.Items) > limit {
		return ErrCashoutAssetUnavailable
	}
	for _, item := range result.Items {
		if item.CashoutID <= after {
			return ErrCashoutAssetConflict
		}
		if err := s.expireUnpaidProfile(ctx, item, before); err != nil {
			return err
		}
		after = item.CashoutID
	}
	if len(result.Items) < limit {
		after = ""
	}
	cashoutRetentionCursor.afterID = after
	return nil
}

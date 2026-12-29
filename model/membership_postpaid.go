package model

import (
	"context"
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// MembershipPostpaid marks an in-memory quote, never a pending ledger row.
const MembershipPostpaid = "postpaid"

// MembershipRelayCharge contains only the original pricing and the terminal
// usage. It can be retried without the transport, API key or current catalog.
type MembershipRelayCharge struct {
	Quote     MembershipBillingRecord
	Actual    int64
	ChannelID int
	Billable  bool
}

func (c MembershipRelayCharge) Settle(ctx context.Context) (*MembershipBillingRecord, error) {
	return c.SettleWithAccounting(ctx, nil)
}

// SettleWithAccounting records the consume log (or its outbox event) in
// the same transaction as a new debit. A replay skips both writes.
func (c MembershipRelayCharge) SettleWithAccounting(ctx context.Context, accountLog func(*gorm.DB, *MembershipBillingRecord) error) (*MembershipBillingRecord, error) {
	q := c.Quote
	if q.Scope != MembershipBillingScopeRelay || q.Source != MembershipSource || q.State != MembershipPostpaid ||
		q.AccountID <= 0 || q.UserID <= 0 || q.RequestID == "" || q.RequestHash == "" || q.ReservedQuota != 0 ||
		q.TokenReserved != 0 || c.Actual < 0 || c.Actual > math.MaxInt32 {
		return nil, ErrMembershipInvalidInput
	}
	var result MembershipBillingRecord
	err := MembershipTransaction(ctx, func(tx *gorm.DB) error {
		// The same User -> Ledger -> Account -> Token order is used for
		// reservations. A renewal cannot redirect this debit to a new account.
		if _, _, err := lockMembershipUserTx(tx, q.UserID); err != nil {
			return err
		}
		var existing MembershipBillingRecord
		err := tx.First(&existing, "request_id = ?", q.RequestID).Error
		if err == nil {
			if existing.UserID != q.UserID || existing.AccountID != q.AccountID || existing.RequestHash != q.RequestHash ||
				existing.Scope != q.Scope || existing.Source != q.Source || existing.State != "settled" || existing.ActualQuota != c.Actual {
				return ErrMembershipConflict
			}
			result = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var account MembershipAccount
		if err := lockForUpdate(tx).First(&account, "id = ? AND user_id = ?", q.AccountID, q.UserID).Error; err != nil {
			return err
		}
		// Existing task/image/legacy reservations belong to those payers.
		if account.AmountUsed < 0 || account.AmountReserved < 0 || account.AmountTotal < account.AmountUsed || account.Available() < 0 {
			return ErrMembershipConflict
		}
		charged := min(c.Actual, account.Available())
		now := common.GetTimestamp()
		var keyDebit, keyUsed int64
		if q.TokenID > 0 && charged > 0 {
			var key Token
			err := lockForUpdate(tx).First(&key, "id = ? AND user_id = ?", q.TokenID, q.UserID).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			// Deleting a key after dispatch does not erase the payer's usage.
			if err == nil {
				if !key.UnlimitedQuota {
					charged = min(charged, max(0, int64(key.RemainQuota)))
					key.RemainQuota -= int(charged)
					keyDebit = charged
				}
				// UsedQuota is a reporting counter. Only the spendable balance
				// limits the debit. Record the exact increment for quality refunds.
				if key.UsedQuota >= 0 && key.UsedQuota < math.MaxInt32 {
					keyUsed = min(charged, math.MaxInt32-int64(key.UsedQuota))
					key.UsedQuota += int(keyUsed)
				}
				key.AccessedTime = now
				if err := tx.Save(&key).Error; err != nil {
					return err
				}
			}
		}
		if charged > 0 {
			account.AmountUsed += charged
			if account.Status == MembershipActive {
				if account.ExpiresAt <= now {
					account.Status = MembershipExpired
				} else if account.AmountUsed == account.AmountTotal {
					account.Status = MembershipExhausted
				}
			}
			if err := tx.Save(&account).Error; err != nil {
				return err
			}
		}
		result = q
		result.ActualQuota, result.ChargedQuota, result.ExcessQuota = c.Actual, charged, c.Actual-charged
		result.State, result.SettledAt, result.Applied = "settled", now, true
		result.TokenQuotaDebited = keyDebit > 0
		result.RemainingQuota = account.Available()
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := captureQualityDurableTx(tx, "membership:"+q.RequestID, q.UserID, q.Source, "", q.AccountID, charged, q.TokenID, keyDebit, keyUsed, false); err != nil {
			return err
		}
		if err := accountMembershipRelayTx(tx, &result, c.ChannelID, c.Billable); err != nil {
			return err
		}
		if accountLog != nil {
			return accountLog(tx, &result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	MembershipBillingAfterCommit(&result)
	return &result, nil
}

// No member funds are outstanding when a request ends without final usage.
// Close only an existing quality receipt, without creating a billing record.
func CloseUnbilledMembershipRelay(q MembershipBillingRecord) error {
	if !QualityReady() {
		return nil
	}
	if q.State != MembershipPostpaid || q.Source != MembershipSource || q.Scope != MembershipBillingScopeRelay {
		return ErrMembershipInvalidInput
	}
	return membershipTransaction(func(tx *gorm.DB) error {
		return captureQualityDurableTx(tx, "membership:"+q.RequestID, q.UserID, q.Source, "", q.AccountID, 0, q.TokenID, 0, 0, true)
	})
}

// InsertMembershipConsumeLog uses the owning ledger transaction when the log
// store is local. Separate stores are delivered only after the debit commits.
func InsertMembershipConsumeLog(tx *gorm.DB, log *Log) error {
	if err := snapshotUserTenant(tx, log.UserId, &log.TenantID); err != nil {
		return err
	}
	return tx.Create(log).Error
}

// DeliverMembershipConsumeLog serializes retries on the immutable debit row.
// This also covers a lost acknowledgement from an independent log database.
func DeliverMembershipConsumeLog(ctx context.Context, log *Log) error {
	if LOG_DB == nil {
		return errors.New("log database is not configured")
	}
	return MembershipTransaction(ctx, func(tx *gorm.DB) error {
		var record MembershipBillingRecord
		if err := lockForUpdate(tx).First(&record, "request_id = ?", log.RequestId).Error; err != nil {
			return err
		}
		if record.Scope != MembershipBillingScopeRelay || record.Source != MembershipSource || record.State != "settled" || record.UserID != log.UserId || record.ChargedQuota != int64(log.Quota) || log.Type != LogTypeConsume {
			return ErrMembershipConflict
		}
		dest := tx
		if LOG_DB != DB {
			dest = LOG_DB.WithContext(ctx)
		}
		var existing int64
		if err := dest.Model(&Log{}).Where("request_id = ? AND user_id = ? AND type = ?", log.RequestId, log.UserId, LogTypeConsume).Count(&existing).Error; err != nil || existing > 0 {
			return err
		}
		if err := snapshotUserTenant(tx, log.UserId, &log.TenantID); err != nil {
			return err
		}
		return dest.Create(log).Error
	})
}

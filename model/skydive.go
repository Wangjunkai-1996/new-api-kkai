package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// One receipt and one wallet hold per call. No transport data or credentials.
type SkydiveSession struct {
	ID         string `gorm:"primaryKey;size:36" json:"id"`
	UserID     int    `gorm:"index:idx_sky_open" json:"-"`
	TokenID    int    `json:"-"`
	PerMinute  int    `json:"quota_per_minute"`
	UsedMS     int64  `json:"used_ms"`
	Charged    int    `json:"charged_quota"`
	Closed     bool   `gorm:"index:idx_sky_open" json:"closed"`
	Expires    int64  `gorm:"index" json:"-"`
	UseGroup   string `gorm:"type:varchar(64);not null" json:"-"`
	LogPending bool   `gorm:"index:idx_sky_pending;not null" json:"-"`
	SettledAt  int64  `gorm:"index:idx_sky_pending;not null" json:"-"`
}

const SkydiveMaxMS = 60000

// Neither the order UUID nor the provider session ID belongs in the shared audit stream.
func SkydiveReference(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16])
}

// Match the authenticated request again on the writer. A key can be rotated,
// moved or widened while the media worker and lease service are being probed.
type SkydiveScope struct {
	UserGroup, TokenGroup, Key, ClientIP string
	AdmissionUntil                       int64
	PinnedTokenID                        int
}

func (s SkydiveScope) Allows(u *User, t *Token) bool {
	now := time.Now().Unix()
	// Ordinary, quota-limited keys require a separate, time-bounded grant.
	// Recheck the grant and the key's own model policy inside the wallet lock.
	allowed := t.ExpiredTime > now && t.ModelLimitsEnabled && t.ModelLimits == "skydive"
	if s.AdmissionUntil != 0 {
		allowed = s.PinnedTokenID > 0 && t.Id == s.PinnedTokenID && s.AdmissionUntil > now &&
			s.AdmissionUntil <= now+86400 && (t.ExpiredTime == -1 || t.ExpiredTime > now) &&
			(!t.ModelLimitsEnabled || t.GetModelLimitsMap()["skydive"])
	}
	return allowed && s.Key != "" && t.Key == s.Key && s.UserGroup == u.Group && s.TokenGroup == t.Group &&
		u.Status == common.UserStatusEnabled && u.TenantID == PlatformTenantID &&
		t.TenantID == u.TenantID && t.UserId == u.Id && t.Status == common.TokenStatusEnabled &&
		!t.UnlimitedQuota && !t.CrossGroupRetry && ValidateUserTokenIP(t, s.ClientIP) == nil
}

func (s SkydiveSession) cost() (int, error) {
	if s.PerMinute < 60 || s.PerMinute > 1_000_000_000 || s.UsedMS < 0 || s.UsedMS > SkydiveMaxMS {
		return 0, ErrTaskBillingInvalidRequest
	}
	seconds := (s.UsedMS + 999) / 1000
	amount, clamp := common.QuotaFromDecimalChecked(decimal.NewFromInt(int64(s.PerMinute) * seconds).Div(decimal.NewFromInt(60)))
	if clamp != nil || amount < 0 || amount > s.PerMinute {
		return 0, ErrTaskBillingInvalidRequest
	}
	return amount, nil
}

func skyInvalidate(user int, key string) {
	if err := InvalidateUserCache(user); err != nil {
		common.SysError("skydive wallet cache invalidation failed")
	}
	if key != "" {
		if err := invalidateTokenCacheForMutation(key); err != nil {
			common.SysError("skydive token cache invalidation failed")
		}
	}
}

// A chargeable test session needs both the wallet receipt and a usage log.
// The option can change while an existing session is running.
func SkydiveAccountingReady() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return LOG_DB != nil && common.LogConsumeEnabled
}

func ReserveSkydive(ctx context.Context, id string, uid, tid, rate int, scope SkydiveScope) error {
	if !SkydiveAccountingReady() {
		return ErrTaskAccountingNotReady
	}
	r := SkydiveSession{ID: id, UserID: uid, TokenID: tid, PerMinute: rate, Expires: time.Now().Unix() + 120}
	if _, err := r.cost(); err != nil || len(id) != 36 || uid < 1 || tid < 1 || common.BatchUpdateEnabled {
		return ErrTaskBillingInvalidRequest
	}
	var key string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var u User
		if e := lockForUpdate(tx).First(&u, uid).Error; e != nil {
			return e
		}
		if u.Status != common.UserStatusEnabled || u.TenantID != PlatformTenantID {
			return ErrTaskBillingInvalidRequest
		}
		var count int64
		if e := tx.Model(&SkydiveSession{}).Where("(user_id = ? AND closed = ?) OR id = ?", uid, false, id).Count(&count).Error; e != nil {
			return e
		}
		if count != 0 {
			return ErrTaskBillingStateConflict
		}
		var token Token
		if e := lockForUpdate(tx).Where("user_id = ?", uid).First(&token, tid).Error; e != nil {
			return e
		}
		if !scope.Allows(&u, &token) {
			return ErrTaskBillingInvalidRequest
		}
		r.UseGroup = token.Group
		if r.UseGroup == "" {
			r.UseGroup = u.Group
		}
		key = token.Key
		if e := tx.Create(&r).Error; e != nil {
			return e
		}
		tracked, e := SetWalletRefundUsageTx(tx, uid, "skydive:"+id, int64(rate), "reserve")
		if e != nil {
			return e
		}
		if !tracked {
			if e = reserveTaskWallet(tx, uid, rate); e != nil {
				return e
			}
		}
		return reserveTaskToken(tx, uid, tid, rate)
	})
	if err == nil {
		skyInvalidate(uid, key)
	}
	return err
}

// UsedMS comes exclusively from the authenticated relay's monotonic clock.
// Committed progress is a lower bound for recovery, never a sum of heartbeats.
func MeterSkydive(ctx context.Context, id string, ms int64) error {
	if ms < 0 || ms > SkydiveMaxMS {
		return ErrTaskBillingInvalidRequest
	}
	res := DB.WithContext(ctx).Model(&SkydiveSession{}).Where("id = ? AND closed = ? AND used_ms < ?", id, false, ms).Update("used_ms", ms)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// MySQL reports changed rows by default. A retransmitted checkpoint
		// is idempotent only while this exact session is still open.
		var same int64
		if err := DB.WithContext(ctx).Model(&SkydiveSession{}).Where("id = ? AND closed = ? AND used_ms = ?", id, false, ms).Count(&same).Error; err != nil {
			return err
		}
		if same == 1 {
			return nil
		}
	}
	if res.RowsAffected != 1 {
		return ErrTaskBillingStateConflict
	}
	return nil
}

func FinishSkydive(ctx context.Context, id string, ms int64) (SkydiveSession, bool, error) {
	var r SkydiveSession
	var key string
	applied := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ?", id).First(&r).Error; err != nil {
			return err
		}
		if r.Closed {
			return nil
		}
		if ms < 0 || ms > SkydiveMaxMS {
			return ErrTaskBillingInvalidRequest
		}
		r.UsedMS = max(ms, r.UsedMS)
		cost, e := r.cost()
		if e != nil {
			return e
		}
		r.Charged = cost
		delta := cost - r.PerMinute
		decision := "settle"
		if cost == 0 {
			decision = "release"
		}
		tracked, e := SetWalletRefundUsageTx(tx, r.UserID, "skydive:"+id, int64(cost), decision)
		if e != nil {
			return e
		}
		if !tracked && delta < 0 {
			if e = increaseUserQuotaWithDB(tx, r.UserID, int64(-delta)); e != nil {
				return e
			}
		}
		task := Task{UserId: r.UserID, PrivateData: TaskPrivateData{TokenId: r.TokenID}}
		key, e = adjustTaskToken(tx, &task, delta)
		if e != nil {
			return e
		}
		// An intervening authentication attempt may have marked a fully
		// reserved token exhausted. Only restore that exact state on refund.
		if delta < 0 {
			if e = tx.Model(&Token{}).Where("id = ? AND user_id = ? AND status = ? AND remain_quota > 0 AND unlimited_quota = ?", r.TokenID, r.UserID, common.TokenStatusExhausted, false).Update("status", common.TokenStatusEnabled).Error; e != nil {
				return e
			}
		}
		if cost > 0 {
			user := tx.Model(&User{}).Where("id = ?", r.UserID).Updates(map[string]any{"used_quota": gorm.Expr("used_quota + ?", cost), "request_count": gorm.Expr("request_count + 1")})
			if user.Error != nil {
				return user.Error
			}
			if user.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		r.Closed = true
		r.SettledAt = time.Now().Unix()
		// If logging was turned off after reservation, keep the marker.
		// The recovery job will drain it when logging is enabled again.
		r.LogPending = cost > 0
		res := tx.Model(&r).Where("closed = ?", false).Updates(map[string]any{"closed": true, "used_ms": r.UsedMS, "charged": cost, "settled_at": r.SettledAt, "log_pending": r.LogPending})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrTaskBillingStateConflict
		}
		applied = true
		return nil
	})
	if applied && err == nil {
		skyInvalidate(r.UserID, key)
		if r.LogPending {
			if e := recordSkydiveUsage(ctx, id); e != nil {
				common.SysError("skydive: usage log pending recovery")
			} else {
				r.LogPending = false
			}
		}
		// Include zero-charge releases and crash recovery. A replay of an
		// already closed receipt does not generate another settlement.
		event, e := common.Marshal(map[string]any{
			"order_ref": SkydiveReference(r.ID), "used_ms": r.UsedMS,
			"reserved_quota": r.PerMinute, "charged_quota": r.Charged,
			"released_quota": r.PerMinute - r.Charged, "log_pending": r.LogPending,
		})
		if e == nil {
			common.SysLog("skydive.settled " + string(event))
		}
	}
	return r, applied && err == nil, err
}

// Serialize log insertion on the receipt. A crash after a separate log DB
// commits leaves the pending flag set. A retry checks the stable request ID.
func recordSkydiveUsage(ctx context.Context, id string) error {
	if !SkydiveAccountingReady() {
		return ErrTaskAccountingNotReady
	}
	var log Log
	created := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var r SkydiveSession
		if err := lockForUpdate(tx).Where("id = ?", id).First(&r).Error; err != nil {
			return err
		}
		if !r.LogPending {
			return nil
		}
		if !r.Closed || r.Charged <= 0 || r.SettledAt <= 0 {
			return ErrTaskBillingStateConflict
		}
		logs := tx
		if LOG_DB != DB {
			logs = LOG_DB.WithContext(ctx)
		}
		rid := "skydive:" + id
		var existing []Log
		if err := logs.Select("user_id", "token_id", "quota", "model_name", "use_time").Where("request_id = ? AND type = ?", rid, LogTypeConsume).Limit(2).Find(&existing).Error; err != nil {
			return err
		}
		seconds := int((r.UsedMS + 999) / 1000)
		if len(existing) > 0 {
			old := existing[0]
			if len(existing) != 1 || old.UserId != r.UserID || old.TokenId != r.TokenID || old.Quota != r.Charged || old.ModelName != "skydive" || old.UseTime != seconds {
				return ErrTaskBillingStateConflict
			}
		} else {
			var owner User
			var token Token
			if err := tx.Unscoped().Select("username").Where("id = ? AND tenant_id = ?", r.UserID, PlatformTenantID).Limit(1).Find(&owner).Error; err != nil {
				return err
			}
			if err := tx.Unscoped().Select("name").Where("id = ? AND user_id = ? AND tenant_id = ?", r.TokenID, r.UserID, PlatformTenantID).Limit(1).Find(&token).Error; err != nil {
				return err
			}
			log = Log{Type: LogTypeConsume, RequestId: rid, UserId: r.UserID, Username: owner.Username, TokenId: r.TokenID, TokenName: token.Name, ModelName: "skydive", Group: r.UseGroup,
				CreatedAt: r.SettledAt, Quota: r.Charged, UseTime: seconds, IsStream: true, Content: "Skydive " + id, Other: NewLogOther().JSONString()}
			if err := logs.Create(&log).Error; err != nil {
				return err
			}
			created = true
		}
		updated := tx.Model(&r).Where("log_pending = ?", true).Update("log_pending", false)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrTaskBillingStateConflict
		}
		return nil
	})
	if err == nil && created && common.DataExportEnabled {
		LogQuotaData(QuotaDataLogParams{UserID: log.UserId, Username: log.Username, ModelName: log.ModelName, Quota: log.Quota, CreatedAt: log.CreatedAt, UseGroup: log.Group, TokenID: log.TokenId, NodeName: common.NodeName})
	}
	return err
}

// A dead relay cannot run beyond its independent 95 s process deadline.
// Also run on admission so a crash cannot permanently block the wallet.
func ReapSkydive(ctx context.Context, uid int) error {
	var ids []string
	db := DB.WithContext(ctx).Model(&SkydiveSession{})
	q := db.Where("closed = ? AND expires < ?", false, time.Now().Unix())
	if uid > 0 {
		q = q.Where("user_id = ?", uid)
	}
	if err := q.Order("expires, id").Limit(100).Pluck("id", &ids).Error; err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		if _, _, e := FinishSkydive(ctx, id, 0); e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			failures = errors.Join(failures, e)
		}
	}
	if uid > 0 {
		return failures
	}
	var pending []string
	if err := DB.WithContext(ctx).Model(&SkydiveSession{}).Where("log_pending = ?", true).Order("settled_at, id").Limit(100).Pluck("id", &pending).Error; err != nil {
		return errors.Join(failures, err)
	}
	for _, id := range pending {
		if e := recordSkydiveUsage(ctx, id); e != nil {
			failures = errors.Join(failures, e)
		}
	}
	return failures
}

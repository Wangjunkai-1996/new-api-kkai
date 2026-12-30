package model

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	notice "github.com/QuantumNous/new-api/pkg/qualitynotice"
	"gorm.io/gorm"
)

// One immutable launch audience. Address hashes refer to an approved
// snapshot, never to a mutable email address supplied by the caller.
type QualityMailCampaign struct {
	Campaign  string `gorm:"size:64;primaryKey"`
	Digest    string `gorm:"size:64;not null"`
	CopyHash  string `gorm:"size:64;not null"`
	Version   int64
	NextAtMS  int64 `gorm:"column:next_at_ms"`
	Operator  int
	CreatedAt time.Time
}
type QualityMailDelivery struct {
	AddressHash string `gorm:"size:64;primaryKey"`
	UserID      int    `gorm:"uniqueIndex;not null"`

	State        notice.Outcome `gorm:"size:20;index"`
	Attempts     int
	Unsubscribed bool
	Operator     int
	UpdatedAt    time.Time
}

// Every attempt keeps its own opt-out link, including late deliveries.
type QualityMailAttempt struct {
	TokenHash string         `gorm:"size:64;primaryKey"`
	UserID    int            `gorm:"not null;uniqueIndex:uq_qmail_attempt"`
	Number    int            `gorm:"not null;uniqueIndex:uq_qmail_attempt"`
	State     notice.Outcome `gorm:"size:20"`
	Operator  int
	CreatedAt time.Time
	UpdatedAt time.Time
}

type QualityMailRequest struct {
	Action  string         `json:"action"`
	Digest  string         `json:"digest"`
	Version int64          `json:"version"`
	Limit   int            `json:"limit"`
	UserID  int            `json:"user_id"`
	Outcome notice.Outcome `json:"outcome"`
}
type QualityMailReport struct {
	Digest       string                   `json:"digest"`
	Version      int64                    `json:"version"`
	NextAtMS     int64                    `json:"next_at_ms"`
	Counts       map[notice.Outcome]int64 `json:"counts"`
	Unsubscribed int64                    `json:"unsubscribed"`
	Uncertain    []int                    `json:"uncertain_user_ids,omitempty"`
}

// The approved list contains only addresses confirmed subscribed AND
// deliverable. Absence of the file, invalid data and missing rows never opt in.
func qualityMailApprovals() (map[string]bool, error) {
	f, err := os.Open(os.Getenv("KKAI_QUALITY_MAIL_APPROVALS"))
	if err != nil {
		return nil, notice.ErrPreferences
	}
	defer f.Close()
	entries := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		value := strings.TrimSpace(scanner.Text())
		if value == "" {
			continue
		}
		if _, err := hex.DecodeString(value); err != nil || len(value) != 64 {
			return nil, notice.ErrPreferences
		}
		entries[strings.ToLower(value)] = true
	}
	if scanner.Err() != nil || len(entries) == 0 {
		return nil, notice.ErrPreferences
	}
	return entries, nil
}

func qualityMailCopyHash() string {
	d := notice.LaunchDraft()
	return notice.Fingerprint(strings.Join([]string{d.Campaign, d.Origin, d.Subject, d.HTML, d.Text, notice.UnsubscribePath}, "\x00"))
}

func qualityMailAudience(db *gorm.DB, approved map[string]bool) ([]QualityMailDelivery, string, error) {
	digest := sha256.New()
	fmt.Fprintln(digest, qualityMailCopyHash())
	var users []User
	var list []QualityMailDelivery
	seen := map[string]bool{}
	err := db.Select("id", "email").Where("tenant_id=0 AND status=? AND email<>''", common.UserStatusEnabled).FindInBatches(&users, 500, func(_ *gorm.DB, _ int) error {
		for _, u := range users {
			address := notice.NormalizeAddress(u.Email)
			hash := notice.Fingerprint(address)
			if address == "" || seen[hash] || !approved[hash] {
				continue
			}
			seen[hash] = true
			fmt.Fprintf(digest, "%d=%s\n", u.Id, hash)
			list = append(list, QualityMailDelivery{AddressHash: hash, UserID: u.Id, State: notice.Queued})
		}
		return nil
	}).Error
	return list, hex.EncodeToString(digest.Sum(nil)), err
}

func QualityMailStatus(db *gorm.DB) (QualityMailReport, error) {
	var c QualityMailCampaign
	var r QualityMailReport
	err := db.Where("campaign=?", notice.LaunchID).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	r.Digest, r.Version, r.NextAtMS = c.Digest, c.Version, c.NextAtMS
	r.Counts = map[notice.Outcome]int64{}
	var totals []struct {
		State notice.Outcome
		Total int64
	}
	q := db.Model(&QualityMailDelivery{})
	if err := q.Session(&gorm.Session{}).Select("state, count(*) AS total").Group("state").Scan(&totals).Error; err != nil {
		return r, err
	}
	for _, row := range totals {
		r.Counts[row.State] = row.Total
	}
	if err := q.Session(&gorm.Session{}).Where("unsubscribed=?", true).Count(&r.Unsubscribed).Error; err != nil {
		return r, err
	}
	err = q.Where("state=?", notice.Unknown).Order("user_id").Limit(100).Pluck("user_id", &r.Uncertain).Error
	return r, err
}

// A recipient can opt out after the launch is closed. A GET, such as a mail
// scanner opening the message, never consumes the link.
func UnsubscribeQualityMail(db *gorm.DB, token string) error {
	if len(token) != 64 {
		return ErrQualityInvalid
	}
	if _, err := hex.DecodeString(token); err != nil {
		return ErrQualityInvalid
	}
	key := notice.Fingerprint(token)
	return db.Transaction(func(tx *gorm.DB) error {
		var attempt QualityMailAttempt
		if err := tx.Where("token_hash=?", key).Take(&attempt).Error; err != nil {
			return err
		}
		var row QualityMailDelivery
		if err := lockForUpdate(tx).Where("user_id=?", attempt.UserID).Take(&row).Error; err != nil {
			return err
		}
		if row.Unsubscribed {
			return nil
		}
		return tx.Model(&row).Update("unsubscribed", true).Error
	})
}

func RunQualityMail(ctx context.Context, actor int, in QualityMailRequest) (QualityMailReport, error) {
	if qualityMaintenance() {
		return QualityMailReport{}, ErrQualityConflict
	}
	return runQualityMail(DB.WithContext(ctx), actor, in, common.SendNotificationEmail, QualityPromotion)
}

type qualityMailSender func(subject, address, html string) error

func runQualityMail(db *gorm.DB, actor int, in QualityMailRequest, send qualityMailSender, ready func(*gorm.DB) bool) (QualityMailReport, error) {
	var empty QualityMailReport
	if actor <= 0 {
		return empty, ErrQualityInvalid
	}
	if in.Action == "reconcile" {
		if err := reconcileQualityMail(db, actor, in); err != nil {
			return empty, err
		}
		return QualityMailStatus(db)
	}
	approved, err := qualityMailApprovals()
	if err != nil {
		return empty, err
	}
	if !ready(db) {
		return empty, ErrQualityCoverage
	}
	if in.Action == "preview" || in.Action == "freeze" {
		list, digest, err := qualityMailAudience(db, approved)
		if err != nil {
			return empty, err
		}
		if in.Action == "preview" {
			return QualityMailReport{Digest: digest, Counts: map[notice.Outcome]int64{notice.Queued: int64(len(list))}}, nil
		}
		if len(list) == 0 || digest != in.Digest {
			return empty, ErrQualityConflict
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			c := QualityMailCampaign{Campaign: notice.LaunchID, Digest: digest, CopyHash: qualityMailCopyHash(), Version: 1, Operator: actor}
			var n int64
			if err := tx.Model(&c).Where("campaign=?", c.Campaign).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrQualityConflict
			}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
			return tx.CreateInBatches(&list, 100).Error
		})
		if err != nil {
			return empty, err
		}
		return QualityMailStatus(db)
	}
	if in.Action != "send" || in.Limit < 1 || in.Limit > 50 || in.Version < 1 {
		return empty, ErrQualityInvalid
	}
	if os.Getenv("KKAI_QUALITY_MAIL_SEND") != notice.LaunchID {
		return empty, ErrQualityCoverage
	}
	if _, err := notice.LaunchMessage(strings.Repeat("0", 64)); err != nil {
		return empty, err
	}
	if err := sendQualityBatch(db, actor, in, send, ready); err != nil {
		return empty, err
	}
	return QualityMailStatus(db)
}

// Reserve a batch in a short transaction. Each subsequent claim also checks
// the batch version and extends the cooldown. A stalled process cannot send
// more messages once a later operator takes over.
func sendQualityBatch(db *gorm.DB, actor int, in QualityMailRequest, send qualityMailSender, ready func(*gorm.DB) bool) error {
	var ids []int
	err := db.Transaction(func(tx *gorm.DB) error {
		var c QualityMailCampaign
		if err := lockForUpdate(tx).Where("campaign=?", notice.LaunchID).Take(&c).Error; err != nil {
			return err
		}
		now := time.Now()
		if c.CopyHash != qualityMailCopyHash() || c.Digest != in.Digest || c.Version != in.Version || c.NextAtMS > now.UnixMilli() {
			return ErrQualityConflict
		}
		if err := tx.Model(&QualityMailDelivery{}).Where("state IN ? AND attempts < ?", []notice.Outcome{notice.Queued, notice.NotDelivered}, 3).Order("attempts,user_id").Limit(in.Limit).Pluck("user_id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return ErrQualityConflict
		}
		c.NextAtMS = now.Add(time.Minute).UnixMilli()
		c.Version++
		c.Operator = actor
		return tx.Save(&c).Error
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := db.Statement.Context.Err(); err != nil {
			return err
		}
		if !ready(db) || os.Getenv("KKAI_QUALITY_MAIL_SEND") != notice.LaunchID {
			return ErrQualityCoverage
		}
		token := make([]byte, 32)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		raw := hex.EncodeToString(token)
		msg, err := notice.LaunchMessage(raw)
		if err != nil {
			return err
		}
		approved, err := qualityMailApprovals()
		if err != nil {
			return err
		}
		address, err := claimQualityMail(db, in.Version+1, id, actor, approved, notice.Fingerprint(raw))
		if err != nil {
			return err
		}
		if address == "" {
			continue
		}
		// A timeout can occur after provider acceptance. Preserve Unknown until
		// confirmed by an operator and stop the batch on the first transport error.
		if err := send(msg.Subject, address, msg.HTML); err != nil {
			return notice.ErrOutcome
		}
		// Only the acknowledgement outlives a disconnected HTTP caller.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(db.Statement.Context), 5*time.Second)
		err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return recordQualityMail(tx, id, actor, notice.Accepted, notice.Fingerprint(raw))
		})
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

func claimQualityMail(db *gorm.DB, version int64, id, actor int, approved map[string]bool, tokenHash string) (string, error) {
	var address string
	err := db.Transaction(func(tx *gorm.DB) error {
		var c QualityMailCampaign
		if err := lockForUpdate(tx).Where("campaign=?", notice.LaunchID).Take(&c).Error; err != nil {
			return err
		}
		if c.Version != version {
			return ErrQualityConflict
		}
		var row QualityMailDelivery
		if err := lockForUpdate(tx).Where("user_id=?", id).Take(&row).Error; err != nil {
			return err
		}
		if (row.State != notice.Queued && row.State != notice.NotDelivered) || row.Attempts >= 3 {
			return ErrQualityConflict
		}
		var u User
		err := tx.Select("email").Where("tenant_id=0 AND id=? AND status=?", id, common.UserStatusEnabled).Take(&u).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		current := notice.NormalizeAddress(u.Email)
		row.Operator = actor
		if current == "" || notice.Fingerprint(current) != row.AddressHash || row.Unsubscribed || !approved[row.AddressHash] {
			row.State = notice.Suppressed
			return tx.Save(&row).Error
		}
		row.State = notice.Unknown
		row.Attempts++
		attempt := QualityMailAttempt{TokenHash: tokenHash, UserID: id, Number: row.Attempts, State: notice.Unknown, Operator: actor}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		address = current
		return tx.Model(&c).Update("next_at_ms", time.Now().Add(time.Minute).UnixMilli()).Error
	})
	return address, err
}

func reconcileQualityMail(db *gorm.DB, actor int, in QualityMailRequest) error {
	if in.UserID <= 0 || (in.Outcome != notice.Accepted && in.Outcome != notice.Bounced && in.Outcome != notice.NotDelivered) {
		return ErrQualityInvalid
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var c QualityMailCampaign
		if err := lockForUpdate(tx).Where("campaign=?", notice.LaunchID).Take(&c).Error; err != nil {
			return err
		}
		if in.Version != c.Version || in.Digest != c.Digest || c.NextAtMS > time.Now().UnixMilli() {
			return ErrQualityConflict
		}
		if err := recordQualityMail(tx, in.UserID, actor, in.Outcome, ""); err != nil {
			return err
		}
		c.Version++
		c.Operator = actor
		return tx.Save(&c).Error
	})
}

func recordQualityMail(tx *gorm.DB, id, actor int, outcome notice.Outcome, tokenHash string) error {
	var row QualityMailDelivery
	if err := lockForUpdate(tx).Where("user_id=?", id).Take(&row).Error; err != nil {
		return err
	}
	if row.State != notice.Unknown && !(row.State == notice.Accepted && outcome == notice.Bounced) {
		return ErrQualityConflict
	}
	q := tx.Model(&QualityMailAttempt{}).Where("user_id=? AND number=? AND state=?", id, row.Attempts, row.State)
	if tokenHash != "" {
		q = q.Where("token_hash=?", tokenHash)
	}
	updated := q.Update("state", outcome)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return ErrQualityConflict
	}
	return tx.Model(&row).Updates(map[string]any{"state": outcome, "operator": actor}).Error
}

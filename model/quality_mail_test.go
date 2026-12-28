package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	notice "github.com/QuantumNous/new-api/pkg/qualitynotice"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQualityMailCampaign(t *testing.T) {
	now := time.Now().Add(-time.Minute).UnixMilli()
	db, p := qualityDetectionFixture(t, now)
	require.NoError(t, db.Migrator().CreateTable(&User{}))
	t.Setenv("KKAI_QUALITY_MAIL_SEND", "")
	path := filepath.Join(t.TempDir(), "approved")
	t.Setenv("KKAI_QUALITY_MAIL_APPROVALS", path)
	approve := func(addresses ...string) {
		var lines []string
		for _, a := range addresses {
			lines = append(lines, notice.Fingerprint(a+"@example.invalid"))
		}
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0600))
	}
	for i, name := range []string{"one", "two", "three", "four", "five", "ONE", "tenant", "disabled", "not-approved", "deleted", "invalid"} {
		u := User{Id: i + 1, AffCode: common.GetUUID()[:10], Username: name, Email: name + "@example.invalid", Status: common.UserStatusEnabled}
		switch name {
		case "tenant":
			u.TenantID = 4
		case "disabled":
			u.Status = common.UserStatusDisabled
		case "invalid":
			u.Email = "bad"
		}
		require.NoError(t, db.Create(&u).Error)
		if name == "deleted" {
			require.NoError(t, db.Delete(&u).Error)
		}
	}
	do := func(in QualityMailRequest, send qualityMailSender) (QualityMailReport, error) {
		return runQualityMail(db, 7, in, send, QualityPromotion)
	}
	preview := QualityMailRequest{Action: "preview"}
	_, err := do(preview, nil)
	require.ErrorIs(t, err, notice.ErrPreferences)
	approve("one", "two", "three", "four", "five", "disabled", "tenant", "deleted")
	_, err = do(preview, nil)
	require.ErrorIs(t, err, ErrQualityCoverage)
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").UpdateColumn("promotion_enabled", true).Error)
	p = changeDetection(t, db, p, "enable", now+1)
	applyDetection(t, db, p, "passed", now+2)
	r, err := do(preview, nil)
	require.NoError(t, err)
	require.EqualValues(t, 5, r.Counts[notice.Queued])
	freeze := QualityMailRequest{Action: "freeze", Digest: r.Digest}
	approve("one", "two", "three", "four")
	_, err = do(freeze, nil)
	require.ErrorIs(t, err, ErrQualityConflict)
	approve("one", "two", "three", "four", "five")
	r, err = do(freeze, nil)
	require.NoError(t, err)
	_, err = do(freeze, nil)
	require.ErrorIs(t, err, ErrQualityConflict)
	approve("one", "two", "three", "four", "not-approved")
	require.NoError(t, db.Model(&User{}).Where("id=3").Update("email", "new@example.invalid").Error)
	require.NoError(t, db.Model(&User{}).Where("id=4").Update("status", common.UserStatusDisabled).Error)
	var recipients []string
	var token, delayed string
	send := func(subject, address, html string) error {
		recipients = append(recipients, address)
		require.Contains(t, subject, "降智")
		parts := regexp.MustCompile("/api/quality/unsubscribe#([a-f0-9]{64})").FindStringSubmatch(html)
		require.Len(t, parts, 2)
		var claimed QualityMailDelivery
		require.NoError(t, db.Where("address_hash=?", notice.Fingerprint(address)).Take(&claimed).Error)
		require.Equal(t, notice.Unknown, claimed.State)
		if len(recipients) == 1 {
			token = parts[1]
			return nil
		}
		if delayed == "" {
			delayed = parts[1]
		}
		return errors.New("connection closed after DATA")
	}
	in := QualityMailRequest{Action: "send", Version: r.Version, Digest: r.Digest, Limit: 50}
	_, err = do(in, send)
	require.ErrorIs(t, err, ErrQualityCoverage)
	t.Setenv("KKAI_QUALITY_MAIL_SEND", notice.LaunchID)
	_, err = do(in, send)
	require.ErrorIs(t, err, notice.ErrOutcome)
	require.Equal(t, []string{"one@example.invalid", "two@example.invalid"}, recipients)
	r, err = QualityMailStatus(db)
	require.NoError(t, err)
	require.EqualValues(t, 1, r.Counts[notice.Accepted])
	require.Equal(t, []int{2}, r.Uncertain)
	_, err = do(in, send)
	require.ErrorIs(t, err, ErrQualityConflict)
	in.Version = r.Version
	_, err = do(in, send)
	require.ErrorIs(t, err, ErrQualityConflict)
	advance := func() {
		require.NoError(t, db.Model(&QualityMailCampaign{}).Where("campaign=?", notice.LaunchID).Update("next_at_ms", 0).Error)
	}
	advance()
	r, err = do(in, send)
	require.NoError(t, err)
	require.EqualValues(t, 3, r.Counts[notice.Suppressed])
	require.Len(t, recipients, 2)
	require.ErrorIs(t, UnsubscribeQualityMail(db, strings.Repeat("0", 64)), gorm.ErrRecordNotFound)
	for range 2 {
		require.NoError(t, UnsubscribeQualityMail(db, token))
	}
	advance()
	resolve := QualityMailRequest{Action: "reconcile", Version: r.Version, Digest: r.Digest, UserID: 1, Outcome: notice.NotDelivered}
	_, err = do(resolve, nil)
	require.ErrorIs(t, err, ErrQualityConflict)
	resolve.Outcome = notice.Bounced
	r, err = do(resolve, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, r.Unsubscribed)
	require.EqualValues(t, 1, r.Counts[notice.Bounced])
	for attempt := 1; attempt <= 3; attempt++ {
		advance()
		resolve.UserID, resolve.Version, resolve.Outcome = 2, r.Version, notice.NotDelivered
		r, err = do(resolve, nil)
		require.NoError(t, err)
		in.Version = r.Version
		_, err = do(in, send)
		if attempt == 3 {
			require.ErrorIs(t, err, ErrQualityConflict)
			break
		}
		require.ErrorIs(t, err, notice.ErrOutcome)
		r, err = QualityMailStatus(db)
		require.NoError(t, err)
	}
	require.Len(t, recipients, 4)
	require.NoError(t, UnsubscribeQualityMail(db, delayed))
	r, err = QualityMailStatus(db)
	require.NoError(t, err)
	require.EqualValues(t, 2, r.Unsubscribed)
	var attempts []QualityMailAttempt
	require.NoError(t, db.Where("user_id=?", 2).Order("number").Find(&attempts).Error)
	require.Len(t, attempts, 3)
	for _, a := range attempts {
		require.Equal(t, notice.NotDelivered, a.State)
	}
}

func TestQualityMailMidBatch(t *testing.T) {
	for _, scenario := range []string{"withdrawn", "file_missing", "disconnected", "version_changed"} {
		t.Run(scenario, func(t *testing.T) {
			db := qualityTestDB(t, "sqlite")
			require.NoError(t, db.Migrator().CreateTable(&User{}))
			var approved []string
			for id, name := range []string{"first", "second"} {
				address := name + "@example.invalid"
				approved = append(approved, notice.Fingerprint(address))
				require.NoError(t, db.Create(&User{Id: id + 1, Username: name, AffCode: name, Email: address, Status: common.UserStatusEnabled}).Error)
			}
			file := filepath.Join(t.TempDir(), "list")
			require.NoError(t, os.WriteFile(file, []byte(strings.Join(approved, "\n")), 0600))
			t.Setenv("KKAI_QUALITY_MAIL_APPROVALS", file)
			t.Setenv("KKAI_QUALITY_MAIL_SEND", notice.LaunchID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls int
			send := func(_, address, _ string) error {
				calls++
				require.Equal(t, "first@example.invalid", address)
				switch scenario {
				case "disconnected":
					cancel()
				case "withdrawn":
					require.NoError(t, os.WriteFile(file, []byte(approved[0]), 0600))
				case "file_missing":
					require.NoError(t, os.Remove(file))
				}
				return nil
			}
			run := func(in QualityMailRequest) (QualityMailReport, error) {
				return runQualityMail(db.WithContext(ctx), 11, in, send, func(*gorm.DB) bool { return true })
			}
			preview, err := run(QualityMailRequest{Action: "preview"})
			require.NoError(t, err)
			frozen, err := run(QualityMailRequest{Action: "freeze", Digest: preview.Digest})
			require.NoError(t, err)
			if scenario == "version_changed" {
				require.NoError(t, db.Model(&QualityMailCampaign{}).Where("campaign=?", notice.LaunchID).Update("copy_hash", "old").Error)
			}
			_, err = run(QualityMailRequest{Action: "send", Digest: frozen.Digest, Version: frozen.Version, Limit: 2})
			switch scenario {
			case "disconnected":
				require.ErrorIs(t, err, context.Canceled)
			case "file_missing":
				require.ErrorIs(t, err, notice.ErrPreferences)
			case "version_changed":
				require.ErrorIs(t, err, ErrQualityConflict)
				require.Zero(t, calls)
				return
			default:
				require.NoError(t, err)
			}
			require.Equal(t, 1, calls)
			r, err := QualityMailStatus(db)
			require.NoError(t, err)
			require.EqualValues(t, 1, r.Counts[notice.Accepted])
			require.Empty(t, r.Uncertain)
			if scenario == "withdrawn" {
				require.EqualValues(t, 1, r.Counts[notice.Suppressed])
			} else {
				require.EqualValues(t, 1, r.Counts[notice.Queued])
			}
		})
	}
}

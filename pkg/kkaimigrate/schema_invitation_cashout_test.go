package kkaimigrate

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCashoutExpansionIsOptionalAndProtectsTicketUniqueness(t *testing.T) {
	for _, dialect := range []string{DialectSQLite, DialectPostgres, DialectMySQL} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != DialectSQLite {
				suffix := strings.ToUpper(dialect) + "_TEST_DSN"
				t.Setenv("KKAI_IMAGE_ASYNC_"+suffix, os.Getenv("KKAI_CASHOUT_"+suffix))
				verifyCashoutExpansion(t, newImageAsyncDatabaseFixture(t, dialect))
				return
			}
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			verifyCashoutExpansion(t, db)
		})
	}
}

func verifyCashoutExpansion(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()

	state, err := PlanCashoutExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "pristine", state)
	digest, err := CashoutPlanChecksum(db)
	require.NoError(t, err)
	require.NotEmpty(t, digest)
	require.NoError(t, ApplyCashoutExpansion(ctx, db, Options{DryRun: true}))
	require.ErrorIs(t, ApplyCashoutExpansion(ctx, db, Options{}), ErrUnsafeMigration)
	assert.False(t, db.Migrator().HasTable(&model.CashoutFeedback{}))

	require.NoError(t, ApplyCashoutExpansion(ctx, db, Options{Offline: true}))
	state, err = PlanCashoutExpansion(db)
	require.NoError(t, err)
	assert.Equal(t, "ready", state)
	assert.False(t, db.Migrator().HasTable(&model.RequestTicket{}), "feedback expansion must not provision the ticket center")
	ticketID := int64(19)
	link := model.CashoutFeedback{CashoutID: "TX01", UserID: 42, FeedbackRef: "F1", TicketID: &ticketID}
	require.NoError(t, db.Create(&link).Error)
	require.NoError(t, ApplyCashoutExpansion(ctx, db, Options{Offline: true}))
	var stored model.CashoutFeedback
	require.NoError(t, db.Take(&stored, "cashout_id = ?", link.CashoutID).Error)
	assert.Equal(t, link, stored)
	assert.Error(t, db.Create(&model.CashoutFeedback{CashoutID: "TX02", UserID: 42, FeedbackRef: "F2", TicketID: &ticketID}).Error)
	assert.Error(t, db.Create(&model.CashoutFeedback{CashoutID: "TX02", UserID: 42, FeedbackRef: "F1"}).Error)
	updated, err := CashoutPlanChecksum(db)
	require.NoError(t, err)
	assert.Equal(t, digest, updated)

	// The expansion must also support nested ticket creation and row locking.
	require.NoError(t, db.Migrator().CreateTable(&model.RequestTicket{}, &model.RequestTicketEvent{}))
	first, err := model.CashoutFeedbackTicket(ctx, db, "TX03", 58, "F3", true)
	require.NoError(t, err)
	again, err := model.CashoutFeedbackTicket(ctx, db, "TX03", 58, "F3", true)
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)
	require.NoError(t, db.Migrator().DropIndex(&model.CashoutFeedback{}, "idx_invitation_cashout_feedback_feedback_ref"))
	_, err = PlanCashoutExpansion(db)
	assert.Error(t, err, "missing feedback uniqueness must not pass the opening gate")
	assert.Error(t, ApplyCashoutExpansion(ctx, db, Options{Offline: true}), "do not silently repair existing financial links")
}

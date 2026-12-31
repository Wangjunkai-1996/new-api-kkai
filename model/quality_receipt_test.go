package model

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type receiptSamplePage struct {
	Data common.RawMessage `json:"data"`
}

type receiptSample struct {
	Overview      receiptSamplePage            `json:"overview"`
	Credits       receiptSamplePage            `json:"credits"`
	ByDestination map[string]receiptSamplePage `json:"by_destination"`
	LedgerDay     string                       `json:"ledger_day"`
	Notifications struct {
		Data struct {
			Items []QualityNotification `json:"items"`
		} `json:"data"`
	} `json:"notifications"`
}

func receiptSamples(t *testing.T) map[string]receiptSample {
	t.Helper()
	var samples struct {
		Cases map[string]receiptSample `json:"cases"`
	}
	raw, err := os.ReadFile("../docs/kkai/gpt-quality-guarantee/development/fixtures/receipt-journey.json")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(raw, &samples))
	return samples.Cases
}

func seedReceiptCredit(t *testing.T, db *gorm.DB, user int, c QualityCreditItem, notificationID string) {
	t.Helper()
	batchID := c.Day + "-" + c.DeliveryDay
	day := QualityStatement{StatementID: c.StatementID, UserID: user, Day: c.Day, Revision: 1, State: "credited"}
	require.NoError(t, db.Where("statement_id=?", day.StatementID).FirstOrCreate(&day).Error)
	batch := QualityBatch{BatchID: batchID, Day: c.Day, DeliveryDay: c.DeliveryDay, State: "complete"}
	require.NoError(t, db.Where("batch_id=?", batchID).FirstOrCreate(&batch).Error)
	require.NoError(t, db.Create(&QualityCharge{
		ChargeID: c.ChargeID, UserID: user, BusinessKey: "relay:" + c.ChargeID, RequestID: c.RequestID,
		Model: c.Model, GPT: true, GroupKey: "hidden", GroupUID: "group", SentAtMS: c.SentAtMS, State: "settled", Source: c.Source,
		ChargedQuota: c.ChargedQuota, OtherRefundedQuota: c.OtherRefundedQuota, RefundedQuota: c.RefundedQuota,
	}).Error)
	item := QualityRefundItem{ItemID: c.ChargeID, ChargeID: c.ChargeID, StatementID: c.StatementID, Day: c.Day, UserID: user, BatchID: batchID, State: "credited", SentAtMS: c.SentAtMS}
	require.NoError(t, db.Create(&item).Error)
	for _, p := range c.Credits {
		require.NoError(t, db.Create(&QualityCredit{
			CreditID: p.CreditID, ChargeID: c.ChargeID, ItemID: item.ItemID, BatchID: batchID, UserID: user, AllocationKey: p.CreditID,
			Quota: p.Quota, Destination: p.Destination, CreditedAtMS: p.CreditedAtMS,
		}).Error)
	}
	require.NoError(t, db.Create(&QualityOutbox{ChargeID: c.ChargeID, UserID: user, StatementID: c.StatementID, DeliveryDay: c.DeliveryDay, Quota: c.RefundedQuota,
		NotificationID: notificationID, Pending: notificationID == ""}).Error)
}

func sampleReceiptCredits(t *testing.T, sample receiptSample) []QualityCreditItem {
	t.Helper()
	var page struct {
		Items []QualityCreditItem `json:"items"`
	}
	require.NoError(t, common.Unmarshal(sample.Credits.Data, &page))
	return page.Items
}

func TestQualityReceiptJourney(t *testing.T) {
	samples := receiptSamples(t)
	for _, name := range []string{"empty", "watch", "pending", "paused", "delivery_lag", "paid", "acknowledged", "transfer", "split", "supplement", "multi_day", "next_delivery", "review"} {
		t.Run(name, func(t *testing.T) {
			db := qualityRegressionDB(t)
			t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
			sample := samples[name]
			var clock struct {
				AsOf int64 `json:"as_of_ms"`
			}
			require.NoError(t, common.Unmarshal(sample.Overview.Data, &clock))
			reader := QualityReader{UserID: 17, DB: db.Session(&gorm.Session{NowFunc: func() time.Time { return time.UnixMilli(clock.AsOf) }}), Visible: map[string]string{"default": "", "auto": ""}}
			require.NoError(t, db.Migrator().CreateTable(&Ability{}))
			group := "default"
			if name == "empty" {
				group = "auto"
			}
			require.NoError(t, db.Create(&QualityPolicy{GroupUID: "visible", GroupKey: group, Model: "gpt-5", Mode: "covered"}).Error)
			require.NoError(t, db.Create(&Ability{Group: group, ChannelId: 1, Model: "gpt-5", Enabled: true}).Error)
			notices := sample.Notifications.Data.Items
			for i := range notices {
				n := &notices[i]
				n.UserID = 17
				require.NoError(t, db.Create(n).Error)
				if n.DeliveryDay == sample.LedgerDay {
					for _, c := range sampleReceiptCredits(t, sample) {
						seedReceiptCredit(t, db, 17, c, n.ID)
					}
				} else if n.DeliveryDay == "2026-12-31" {
					for _, c := range sampleReceiptCredits(t, samples["paid"]) {
						seedReceiptCredit(t, db, 17, c, n.ID)
					}
				} else {
					// Historical days have no detailed fixture. Seed their known
					// counts and sums independently of the overview response.
					d, err := time.ParseInLocation(time.DateOnly, n.DeliveryDay, QualityZone)
					require.NoError(t, err)
					day := d.AddDate(0, 0, -1)
					count := map[string]int64{"2026-12-25": 2, "2026-12-17": 6, "2026-12-12": 8, "2026-11-29": 7}[n.DeliveryDay]
					require.Positive(t, count)
					amount := n.CreditedQuota / count
					for j := int64(0); j < count; j++ {
						id := fmt.Sprintf("%s-%d", n.ID, j)
						if j == count-1 {
							amount += n.CreditedQuota % count
						}
						seedReceiptCredit(t, db, 17, QualityCreditItem{
							ChargeID: id, StatementID: "ST-" + day.Format("20060102"), Day: day.Format(time.DateOnly), DeliveryDay: n.DeliveryDay,
							SentAtMS: day.UnixMilli(), Model: "gpt-5", Source: "wallet", ChargedQuota: amount, RefundedQuota: amount,
							Credits: []QualityCreditPart{{CreditID: id, Destination: "wallet", Quota: amount, CreditedAtMS: d.UnixMilli()}},
						}, n.ID)
					}
				}
			}
			switch name {
			case "delivery_lag":
				seedReceiptCredit(t, db, 17, sampleReceiptCredits(t, samples["paid"])[2], "")
			case "pending", "paused":
				require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").Update("paused", name == "paused").Error)
				require.NoError(t, db.Create(&QualityStatement{StatementID: "ST-20261230", Day: "2026-12-30", UserID: 17, DueAtMS: 1798650000000, State: "pending"}).Error)
				for _, c := range sampleReceiptCredits(t, samples["paid"]) {
					require.NoError(t, db.Create(&QualityCharge{ChargeID: c.ChargeID, BusinessKey: "relay:" + c.ChargeID, UserID: 17,
						State: "settled", SentAtMS: c.SentAtMS, ChargedQuota: c.ChargedQuota}).Error)
					require.NoError(t, db.Create(&QualityRefundItem{ItemID: c.ChargeID, ChargeID: c.ChargeID, UserID: 17, Day: c.Day,
						StatementID: c.StatementID, State: "pending", SentAtMS: c.SentAtMS, PendingQuota: c.ChargedQuota}).Error)
				}
			case "review":
				require.NoError(t, db.Model(&QualityStatement{}).Where("statement_id=?", "ST-20261230").Update("state", "partial").Error)
				for _, state := range []string{"review", "awaiting_charge", "excluded"} {
					require.NoError(t, db.Create(&QualityRefundItem{ItemID: state, ChargeID: state, StatementID: "ST-20261230", Day: "2026-12-30", UserID: 17, State: state}).Error)
				}
			}
			got, err := reader.Overview()
			require.NoError(t, err)
			encoded, err := common.Marshal(got)
			require.NoError(t, err)
			assert.JSONEq(t, string(sample.Overview.Data), string(encoded))
			if len(sample.Credits.Data) != 0 {
				n := notices[0]
				f := QualityCreditFilter{NotificationID: n.ID, ExpectedRevision: n.Revision, FromDay: n.DeliveryDay, ToDay: n.DeliveryDay}
				page := &common.PageInfo{Page: 1, PageSize: 20}
				require.NoError(t, reader.Credits(f, page))
				encoded, err = common.Marshal(page)
				require.NoError(t, err)
				assert.JSONEq(t, string(sample.Credits.Data), string(encoded))
			}
			for dest, want := range sample.ByDestination {
				f := QualityCreditFilter{Destination: dest, FromDay: sample.LedgerDay, ToDay: sample.LedgerDay}
				page := &common.PageInfo{Page: 1, PageSize: 20}
				require.NoError(t, reader.Credits(f, page))
				encoded, err = common.Marshal(page)
				require.NoError(t, err)
				assert.JSONEq(t, string(want.Data), string(encoded), dest)
			}
		})
	}
}

func TestQualityReceiptScopes(t *testing.T) {
	db := qualityRegressionDB(t)
	r := QualityReader{DB: db, UserID: 17}
	samples := receiptSamples(t)
	paid := sampleReceiptCredits(t, samples["paid"])
	for i := range paid {
		paid[i].SentAtMS = paid[0].SentAtMS
		paid[i].Credits[0].CreditedAtMS = paid[0].Credits[0].CreditedAtMS
		seedReceiptCredit(t, db, 17, paid[i], "fresh")
	}
	c := paid[0]
	c.Credits = []QualityCreditPart{{CreditID: "other", Quota: c.ChargedQuota, Destination: "wallet", CreditedAtMS: c.Credits[0].CreditedAtMS}}
	c.ChargeID, c.StatementID = "other", "foreign"
	seedReceiptCredit(t, db, 18, c, "other")
	for _, n := range []QualityNotification{
		{ID: "fresh", UserID: 17, Revision: 3, DeliveryDay: "2026-12-31", CreditedQuota: 620000},
		{ID: "other", UserID: 18, Revision: 1, DeliveryDay: "2026-12-31", CreditedQuota: 240000},
		{ID: "older", UserID: 17, Revision: 2, DeliveryDay: "2026-12-25", CreditedQuota: 80000},
	} {
		require.NoError(t, db.Create(&n).Error)
	}
	for _, c := range sampleReceiptCredits(t, samples["transfer"]) {
		seedReceiptCredit(t, db, 17, c, "older")
	}
	for _, i := range []int64{0, 1} {
		sent := paid[0].SentAtMS + i*86400000
		day, id := QualityDay(sent), fmt.Sprintf("pending-%d", i)
		s := QualityStatement{UserID: 17, StatementID: id, Day: day, DueAtMS: sent + 86400000, State: "pending"}
		if i == 0 {
			s.State = "partial"
			s.StatementID = paid[0].StatementID
			require.NoError(t, db.Model(&s).Select("state", "due_at_ms").Updates(&s).Error)
		} else {
			require.NoError(t, db.Create(&s).Error)
		}
		require.NoError(t, db.Create(&QualityCharge{ChargeID: id, BusinessKey: "relay:" + id, UserID: 17, State: "settled", SentAtMS: sent, ChargedQuota: 41, OtherRefundedQuota: 1}).Error)
		require.NoError(t, db.Create(&QualityRefundItem{ChargeID: id, ItemID: id, UserID: 17, StatementID: s.StatementID, Day: day, State: "pending", SentAtMS: sent, PendingQuota: 40}).Error)
	}
	v, err := r.Overview()
	require.NoError(t, err)
	require.NotNil(t, v.Receipt)
	require.NotNil(t, v.Pending)
	assert.EqualValues(t, 2, v.UnreadCount)
	assert.Equal(t, "fresh", v.Receipt.ID)
	assert.Equal(t, paid[0].StatementID, v.Pending.StatementID)
	assert.EqualValues(t, 40, v.Pending.PendingQuota)
	assert.Equal(t, QualityCreditTotal{CreditedQuota: 700000, CreditedCount: 5}, v.Lifetime)
	assert.True(t, v.Receipt.FullRefund)

	f := QualityCreditFilter{NotificationID: "fresh", ExpectedRevision: 3, FromDay: "2026-12-31", ToDay: "2026-12-31"}
	for _, mode := range []struct {
		filter   QualityCreditFilter
		expected []QualityCreditItem
	}{
		{f, paid}, {QualityCreditFilter{Destination: "wallet", FromDay: f.FromDay, ToDay: f.ToDay}, paid[1:]},
	} {
		for i := 0; i <= len(mode.expected); i++ {
			page := &common.PageInfo{Page: i + 1, PageSize: 1}
			require.NoError(t, r.Credits(mode.filter, page))
			assert.Equal(t, len(mode.expected), page.Total)
			items := page.Items.([]QualityCreditItem)
			if i == len(mode.expected) {
				assert.Empty(t, items)
			} else {
				require.Len(t, items, 1)
				assert.Equal(t, mode.expected[i].ChargeID, items[0].ChargeID)
			}
		}
	}

	require.NoError(t, db.Create(&QualityReview{ID: "gap", GroupUID: "group", State: "open", StartAtMS: paid[0].SentAtMS, EndAtMS: paid[0].SentAtMS + 1}).Error)
	v, err = r.Overview()
	require.NoError(t, err)
	assert.False(t, v.Receipt.FullRefund)
	assert.Zero(t, v.ReviewCount)
	require.NoError(t, db.Model(&QualityReview{}).Where("id=?", "gap").Update("end_at_ms", paid[0].SentAtMS).Error)
	v, err = r.Overview()
	require.NoError(t, err)
	assert.True(t, v.Receipt.FullRefund)
	require.NoError(t, db.Model(&QualityCharge{}).Where("charge_id=?", paid[0].ChargeID).Update("key_review_reason", "deleted").Error)
	v, err = r.Overview()
	require.NoError(t, err)
	assert.False(t, v.Receipt.FullRefund)
	require.NoError(t, r.MarkRead("fresh", 3))
	v, err = r.Overview()
	require.NoError(t, err)
	require.NotNil(t, v.Receipt)
	assert.Equal(t, "older", v.Receipt.ID)
	assert.EqualValues(t, 1, v.UnreadCount)
}

func TestQualityReceiptReconciliation(t *testing.T) {
	db := qualityRegressionDB(t)
	c := sampleReceiptCredits(t, receiptSamples(t)["split"])[0]
	seedReceiptCredit(t, db, 17, c, "notice")
	require.NoError(t, db.Create(&QualityNotification{ID: "notice", UserID: 17, Revision: 1, DeliveryDay: c.DeliveryDay, CreditedQuota: 120000}).Error)
	snapshot := QualityCreditFilter{NotificationID: "notice", ExpectedRevision: 1, FromDay: c.DeliveryDay, ToDay: c.DeliveryDay}
	wallet := QualityCreditFilter{Destination: "wallet", FromDay: c.DeliveryDay, ToDay: c.DeliveryDay}
	for _, tc := range []struct {
		name, change string
		onlyNotice   bool
	}{
		{"missing allocation", "DELETE FROM quality_credits WHERE destination='subscription'", false},
		{"foreign allocation", "UPDATE quality_credits SET user_id=18 WHERE destination='subscription'", false},
		{"foreign original", "UPDATE quality_charges SET tenant_id=2", false},
		{"non GPT", "UPDATE quality_charges SET gpt=FALSE", false},
		{"wrong day", "UPDATE quality_batches SET delivery_day='2027-01-01'", false},
		{"wrong charge", "UPDATE quality_charges SET charged_quota=120001", false},
		{"over charge limit", "UPDATE quality_charges SET charged_quota=2147483648, other_refunded_quota=2147363648", false},
		{"wrong debit time", "UPDATE quality_refund_items SET sent_at_ms=sent_at_ms+1", false},
		{"wrong batch", "UPDATE quality_credits SET batch_id='other' WHERE destination='subscription'", false},
		{"hidden invalid sibling", "UPDATE quality_credits SET quota=-1 WHERE destination='subscription'", false},
		{"unlinked statement", "UPDATE quality_statements SET user_id=18", false},
		{"missing outbox", "DELETE FROM quality_outboxes", true},
		{"pending delivery", "UPDATE quality_outboxes SET pending=TRUE", true},
		{"notice mismatch", "UPDATE quality_notifications SET credited_quota=120001", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tx.Exec(tc.change).Error)
			r := QualityReader{DB: tx, UserID: 17}
			v, err := r.Overview()
			require.Error(t, err)
			assert.Nil(t, v)
			page := &common.PageInfo{Page: 1, PageSize: 1}
			require.Error(t, r.Credits(snapshot, page))
			assert.Nil(t, page.Items)
			err = r.Credits(wallet, page)
			if tc.onlyNotice {
				require.NoError(t, err)
				assert.Equal(t, 1, page.Total)
			} else {
				require.Error(t, err)
			}
		})
	}
	r := QualityReader{DB: db, UserID: 17}
	page := &common.PageInfo{Page: 1, PageSize: 1}
	require.NoError(t, r.Credits(snapshot, page))
	require.Len(t, page.Items.([]QualityCreditItem)[0].Credits, 2)
}

func TestQualityReceiptConcurrentDelivery(t *testing.T) {
	if os.Getenv("QUALITY_REGRESSION_postgres_PORT") == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db := qualityRegressionDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(2)
	defer sqlDB.SetMaxOpenConns(1)
	paid := sampleReceiptCredits(t, receiptSamples(t)["paid"])
	for i, c := range paid {
		id := "notice"
		if i == 2 {
			id = ""
		}
		seedReceiptCredit(t, db, 17, c, id)
	}
	require.NoError(t, db.Create(&QualityNotification{ID: "notice", UserID: 17, Revision: 2, DeliveryDay: paid[0].DeliveryDay, CreditedQuota: 440000}).Error)
	r := QualityReader{DB: db, UserID: 17}
	f := QualityCreditFilter{NotificationID: "notice", ExpectedRevision: 2, FromDay: paid[0].DeliveryDay, ToDay: paid[0].DeliveryDay}
	page := &common.PageInfo{Page: 1, PageSize: 20}
	// The first reader has finished counting but hasn't fetched its page.
	// Commit the next notification version through a second connection.
	delivered := false
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:deliver", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["LIMIT"]; !ok || delivered {
			return
		}
		delivered = true
		var isolation, readOnly string
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')").Row().Scan(&isolation, &readOnly))
		require.Equal(t, "repeatable read", isolation)
		require.Equal(t, "on", readOnly)
		require.NoError(t, r.MarkRead("notice", 2))
		require.NoError(t, db.Transaction(func(write *gorm.DB) error {
			if err := write.Model(&QualityNotification{}).Where("id='notice'").Updates(map[string]any{"revision": 3, "credited_quota": 620000}).Error; err != nil {
				return err
			}
			return write.Model(&QualityOutbox{}).Where("charge_id=?", paid[2].ChargeID).Updates(map[string]any{"pending": false, "notification_id": "notice"}).Error
		}))
	}))
	require.NoError(t, r.Credits(f, page))
	require.True(t, delivered)
	require.NoError(t, db.Callback().Row().Remove("test:deliver"))
	assert.Equal(t, 2, page.Total)
	assert.Len(t, page.Items, 2)
	require.ErrorIs(t, r.Credits(f, page), ErrQualityConflict)
	require.ErrorIs(t, r.MarkRead("notice", 2), ErrQualityConflict)
	f.ExpectedRevision = 3
	require.NoError(t, r.Credits(f, page))
	assert.Equal(t, 3, page.Total)
	assert.Len(t, page.Items, 3)
	v, err := r.Overview()
	require.NoError(t, err)
	require.NotNil(t, v.Receipt)
	assert.EqualValues(t, 2, v.Receipt.ReadRevision)
	assert.EqualValues(t, 620000, v.Receipt.CreditedQuota)
	assert.EqualValues(t, 620000, v.Lifetime.CreditedQuota)
}

func TestQualityReceiptTrialAndCancellation(t *testing.T) {
	db := qualityRegressionDB(t)
	r := QualityReader{DB: db, UserID: 17}
	require.NoError(t, db.Create(&QualityOperation{Action: "trial_scope", OperationKey: "active", Result: `{"version":"1","expires_at_ms":2000000000000,"items":[{"charge_id":"private"}]}`}).Error)
	v, err := r.Overview()
	require.NoError(t, err)
	assert.True(t, v.SettlementPaused)
	body, err := common.Marshal(v)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "private")
	require.NoError(t, db.Model(&QualitySettings{}).Where("tenant_id=0").Update("version", 2).Error)
	_, err = r.Overview()
	require.ErrorIs(t, err, ErrQualityReview)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.DB = db.WithContext(ctx)
	_, err = r.Overview()
	require.ErrorIs(t, err, context.Canceled)
}

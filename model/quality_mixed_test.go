package model

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type mixed328Charge struct {
	QualityCharge
	Expected struct {
		Before   string `json:"state_before"`
		After    string `json:"state_after"`
		Reason   string `json:"reason"`
		Refunded int64  `json:"refunded_quota"`
		Net      int64  `json:"net_quota"`
	} `json:"expected"`
}

type mixed328Fixture struct {
	Day       string           `json:"day"`
	UserID    int              `json:"user_id"`
	GroupUID  string           `json:"group_uid"`
	Version   int64            `json:"policy_version,string"`
	Effective int64            `json:"effective_at_ms"`
	Probes    []QualityProbe   `json:"probes"`
	Charges   []mixed328Charge `json:"charges"`
}

// Feed the event boundaries from the two completed probes. The expected
// amounts in the fixture are only consulted after the settlement worker runs.
func seedMixed328(t *testing.T, db *gorm.DB, f mixed328Fixture, expires int64) (int64, MembershipRecoveryLeaderFence) {
	t.Helper()
	require.NoError(t, db.Migrator().CreateTable(&User{}, &KKAIJobLease{}, &MembershipUserState{}, &MembershipAccount{}, &MembershipBillingRecord{}))
	fence := MembershipRecoveryLeaderFence{Name: "mixed", Holder: "worker", Fence: 2}
	require.NoError(t, db.Create(&KKAIJobLease{LeaseName: fence.Name, Holder: fence.Holder, Fence: fence.Fence, LeaseUntil: time.Now().Unix() + 90}).Error)
	p := QualityPolicy{GroupUID: f.GroupUID, GroupKey: "fast", PolicyVersion: f.Version, Mode: "covered", EffectiveAtMS: f.Effective, EvidenceState: "ok"}
	require.NoError(t, db.Create(&p).Error)
	p.VersionSlot, p.ID = f.Version, 0
	require.NoError(t, db.Create(&p).Error)
	start, end := f.Probes[2], f.Probes[4]
	require.NoError(t, db.Create(&QualityEvent{EventID: "mixed", GroupUID: f.GroupUID, GroupKey: p.GroupKey, PolicyVersion: p.PolicyVersion,
		StartProbeID: start.ProbeID, EndProbeID: end.ProbeID, StartAtMS: start.CheckedAtMS, EndAtMS: end.CheckedAtMS, ConfirmedUntilMS: end.CheckedAtMS, EvidenceState: "ok"}).Error)
	require.NoError(t, db.Create(&User{Id: f.UserID, Username: "mixed", Quota: 123}).Error)
	const account = 11
	require.NoError(t, db.Create(&MembershipUserState{UserID: f.UserID, CurrentAccountID: account}).Error)
	var used int64
	for _, row := range f.Charges {
		c := row.QualityCharge
		uid, gpt, err := QualityAttributionTx(db, 0, p.GroupKey, c.Model)
		require.NoError(t, err)
		require.Equal(t, p.GroupUID, uid)
		c.UserID, c.GroupUID, c.GroupKey, c.GPT = f.UserID, uid, p.GroupKey, gpt
		c.SettledAtMS, c.Attempt, c.AssessedQuota, c.State = c.SentAtMS+1000, 1, c.ChargedQuota, "settled"
		switch c.Source {
		case "membership":
			c.AccountID, c.BusinessKey = account, "membership:"+c.RequestID
			used += c.ChargedQuota
			record := MembershipBillingRecord{RequestID: c.RequestID, UserID: c.UserID, AccountID: account, GroupKey: p.GroupKey, Source: MembershipSource, State: "settled", ReservedQuota: c.ChargedQuota, ActualQuota: c.ChargedQuota, ChargedQuota: c.ChargedQuota, SettledAt: c.SettledAtMS / 1000}
			require.NoError(t, db.Create(&record).Error)
		case "wallet":
			c.BusinessKey = "relay:" + c.RequestID
			require.NoError(t, db.Create(qualityReceipt(&c)).Error)
			proofc := testQualityTransport(c)
			require.NoError(t, db.Create(&proofc).Error)
		default:
			t.Fatalf("unexpected charge source %q", c.Source)
		}
		require.NoError(t, db.Create(&c).Error)
	}
	require.NoError(t, db.Create(&MembershipAccount{ID: account, UserID: f.UserID, Status: MembershipActive, AmountTotal: used + 1000, AmountUsed: used, ExpiresAt: expires}).Error)
	return used, fence
}

func TestQualityMixed328(t *testing.T) {
	t.Setenv("WALLET_REFUND_TRACKING_ENABLED", "false")
	t.Setenv("KKAI_QUALITY_MODEL_ALIASES", "")
	oldBatch, oldRedis := common.BatchUpdateEnabled, common.RedisEnabled
	common.BatchUpdateEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.RedisEnabled = oldBatch, oldRedis })
	raw, err := os.ReadFile("../docs/kkai/gpt-quality-guarantee/development/fixtures/case-328.json")
	require.NoError(t, err)
	var f mixed328Fixture
	require.NoError(t, common.Unmarshal(raw, &f))
	require.Len(t, f.Charges, 6)
	require.Len(t, f.Probes, 6)
	due, err := qualityDue(f.Day, "01:00")
	require.NoError(t, err)
	require.EqualValues(t, 1798304400000, due)
	paid := due + 8*time.Minute.Milliseconds()
	for _, tc := range []struct {
		name                    string
		expires, wallet, member int64
	}{
		{"active", paid/1000 + 172800, 390000, 1250000},
		{"expired_before_payment", paid/1000 - 1, 1640000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := qualityRegressionDB(t)
			used, fence := seedMixed328(t, db, f, tc.expires)
			reader := QualityReader{DB: db, UserID: f.UserID, Visible: map[string]string{"fast": "Fast"}}
			page := &common.PageInfo{Page: 1, PageSize: 10}
			var statementID, noticeID string
			var revision int64
			for _, at := range []int64{due - 1, paid, paid, paid + 86400000} {
				require.NoError(t, RunQualitySettlement(t.Context(), fence, at))
				bills, err := reader.Statements(QualityFilter{}, page)
				require.NoError(t, err)
				require.Len(t, bills, 1)
				bill := bills[0]
				require.Equal(t, f.Day, bill.Day)
				require.Equal(t, due, bill.DueAtMS)
				if statementID == "" {
					statementID = bill.StatementID
					require.NotEmpty(t, statementID)
				}
				require.Equal(t, statementID, bill.StatementID)
				require.Zero(t, bill.ReviewCount)
				rows, err := reader.Charges(QualityFilter{}, page)
				require.NoError(t, err)
				require.Len(t, rows, 6)
				byID := make(map[string]QualityChargeView)
				for _, row := range rows {
					byID[row.ChargeID] = row
				}
				for _, row := range f.Charges {
					actual := byID[row.ChargeID]
					require.Equal(t, row.Source, actual.Source)
					require.Equal(t, row.Expected.Reason, actual.Reason)
					require.NotNil(t, actual.NetQuota)
					if at < due {
						require.Equal(t, row.Expected.Before, actual.State)
						require.Equal(t, row.ChargedQuota, *actual.NetQuota)
						require.Empty(t, actual.Credits)
						continue
					}
					require.Equal(t, row.Expected.After, actual.State)
					require.Equal(t, row.Expected.Net, *actual.NetQuota)
					require.Equal(t, row.Expected.Refunded, actual.RefundedQuota)
					if row.Expected.Refunded == 0 {
						require.Empty(t, actual.Credits)
						continue
					}
					require.Len(t, actual.Credits, 1)
					dest := row.Source
					if tc.member == 0 {
						dest = "wallet"
					}
					require.Equal(t, dest, actual.Credits[0].Destination)
					require.Equal(t, paid, actual.Credits[0].CreditedAtMS)
					require.Equal(t, row.Expected.Refunded, actual.Credits[0].Quota)
					require.Equal(t, statementID, actual.StatementID)
				}
				var user User
				var account MembershipAccount
				require.NoError(t, db.First(&user, f.UserID).Error)
				require.NoError(t, db.First(&account, 11).Error)
				unread, err := reader.Notifications(page)
				require.NoError(t, err)
				if at < due {
					require.Zero(t, unread)
					require.Zero(t, page.Total)
					require.Equal(t, "pending", bill.State)
					require.EqualValues(t, 1640000, bill.PendingQuota)
					require.Zero(t, bill.RefundedQuota)
					require.EqualValues(t, 123, user.Quota)
					require.Equal(t, used, account.AmountUsed)
					continue
				}
				require.Equal(t, "credited", bill.State)
				require.EqualValues(t, 3, bill.CreditedCount)
				require.EqualValues(t, 1640000, bill.RefundedQuota)
				require.Zero(t, bill.PendingQuota)
				require.Equal(t, paid, bill.LastCreditedAtMS)
				require.Equal(t, strconv.FormatInt(tc.wallet, 10), bill.Destinations["wallet"])
				require.Equal(t, strconv.FormatInt(tc.member, 10), bill.Destinations["membership"])
				require.Equal(t, 123+tc.wallet, user.Quota)
				require.Equal(t, used-tc.member, account.AmountUsed)
				require.EqualValues(t, 1, unread)
				require.Equal(t, 1, page.Total)
				notices := page.Items.([]QualityNoticeView)
				require.Len(t, notices, 1)
				n := notices[0]
				require.Equal(t, []string{statementID}, n.StatementIDs)
				require.Equal(t, bill.RefundedQuota, n.CreditedQuota)
				if noticeID == "" {
					noticeID, revision = n.ID, n.Revision
					require.NotEmpty(t, n.ID)
				}
				require.Equal(t, noticeID, n.ID)
				require.Equal(t, revision, n.Revision)
			}
		})
	}
}

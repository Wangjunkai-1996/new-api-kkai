package model

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var (
	ErrQualityConflict = errors.New("quality revision conflict")
	ErrQualityInvalid  = errors.New("invalid quality operation")
	ErrQualityCoverage = errors.New("incomplete charge coverage")
	qualityDB          atomic.Pointer[gorm.DB]
	qualityFundingDB   atomic.Pointer[gorm.DB]
	QualityZone        = time.FixedZone("Asia/Shanghai", 8*3600)
)

func QualityReady() bool { return DB != nil && qualityDB.Load() == DB }

type QualitySettings struct {
	TenantID         int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	SettlementTime   string `gorm:"size:5;not null" json:"settlement_time"`
	Paused           bool   `json:"paused"`
	PromotionEnabled bool   `json:"promotion_enabled"`
	Version          int64  `json:"version,string"`
}

type QualityRefundItem struct {
	ItemID           string `gorm:"size:40;primaryKey" json:"item_id"`
	TenantID         int    `gorm:"uniqueIndex:uq_qi_charge;index:idx_qi_day;index:idx_qi_state_day" json:"-"`
	UserID           int    `gorm:"index:idx_qi_day" json:"-"`
	Day              string `gorm:"size:10;index:idx_qi_day;index:idx_qi_state_day" json:"day"`
	ChargeID         string `gorm:"size:40;uniqueIndex:uq_qi_charge;not null" json:"charge_id"`
	StatementID      string `gorm:"size:40;index" json:"statement_id,omitempty"`
	EventID          string `gorm:"size:40;index" json:"event_id,omitempty"`
	BatchID          string `gorm:"size:40;index" json:"batch_id,omitempty"`
	State            string `gorm:"size:24;index;index:idx_qi_state_day" json:"state"`
	Reason           string `gorm:"size:80" json:"reason,omitempty"`
	PolicyVersion    int64  `json:"policy_version,string"`
	PendingQuota     int64  `json:"pending_quota"`
	KeyRestoredQuota int64  `json:"key_restored_quota"`
	SentAtMS         int64  `gorm:"column:sent_at_ms;index" json:"sent_at_ms"`
	CheckedMS        int64  `gorm:"column:checked_ms;index" json:"-"`
}
type QualityStatement struct {
	StatementID string `gorm:"size:40;primaryKey" json:"statement_id"`
	TenantID    int    `gorm:"uniqueIndex:uq_qs_day" json:"-"`
	UserID      int    `gorm:"uniqueIndex:uq_qs_day" json:"-"`
	Day         string `gorm:"size:10;uniqueIndex:uq_qs_day" json:"day"`
	DueAtMS     int64  `gorm:"column:due_at_ms" json:"due_at_ms"`
	Revision    int64  `json:"revision,string"`
	State       string `gorm:"size:24" json:"state"`
}
type QualityBatch struct {
	BatchID       string `gorm:"size:40;primaryKey" json:"batch_id"`
	TenantID      int    `gorm:"uniqueIndex:uq_qb_day" json:"-"`
	Day           string `gorm:"size:10;uniqueIndex:uq_qb_day" json:"day"`
	DeliveryDay   string `gorm:"size:10;uniqueIndex:uq_qb_day" json:"delivery_day"`
	State         string `gorm:"size:24" json:"state"`
	Version       int64  `json:"version,string"`
	RefundedQuota int64  `json:"refunded_quota,string"`
	CreditedCount int64  `json:"credited_count"`
}
type QualityOutbox struct {
	RetryAtMS      int64  `gorm:"column:retry_at_ms;not null;default:0;index"`
	ChargeID       string `gorm:"size:40;primaryKey" json:"-"`
	TenantID       int
	UserID         int
	StatementID    string `gorm:"size:40"`
	DeliveryDay    string `gorm:"size:10"`
	Quota          int64
	Pending        bool   `gorm:"index"`
	NotificationID string `gorm:"size:40;index"`
}
type QualityNotification struct {
	ID            string `gorm:"size:40;primaryKey" json:"id"`
	TenantID      int    `gorm:"uniqueIndex:uq_qn_user" json:"-"`
	UserID        int    `gorm:"uniqueIndex:uq_qn_user" json:"-"`
	DeliveryDay   string `gorm:"size:10;uniqueIndex:uq_qn_user" json:"delivery_day"`
	Revision      int64  `json:"revision,string"`
	ReadRevision  int64  `json:"read_revision,string"`
	CreditedQuota int64  `json:"credited_quota,string"`
}
type QualityNoticeView struct {
	QualityNotification
	StatementIDs []string `gorm:"-" json:"statement_ids"`
	ReviewCount  int64    `gorm:"-" json:"review_count"`
}
type QualityReview struct {
	ResolvedAtMS int64  `gorm:"column:resolved_at_ms" json:"resolved_at_ms"`
	ID           string `gorm:"size:40;primaryKey" json:"id"`
	TenantID     int    `gorm:"uniqueIndex:uq_qr_obj" json:"-"`
	GroupUID     string `gorm:"column:group_uid;size:40;uniqueIndex:uq_qr_obj" json:"group_uid"`
	EventID      string `gorm:"size:40" json:"event_id"`
	ChargeID     string `gorm:"size:40;uniqueIndex:uq_qr_obj" json:"charge_id,omitempty"`
	Reason       string `gorm:"size:80;uniqueIndex:uq_qr_obj" json:"reason"`
	StartAtMS    int64  `gorm:"column:start_at_ms;uniqueIndex:uq_qr_obj" json:"start_at_ms"`
	EndAtMS      int64  `gorm:"column:end_at_ms" json:"end_at_ms"`
	State        string `gorm:"size:24" json:"state"`
	Evidence     string `gorm:"size:191" json:"evidence,omitempty"`
	ActorID      int    `json:"actor_id"`
	Version      int64  `json:"version,string"`
}
type QualityOperation struct {
	ID           int64  `gorm:"primaryKey"`
	TenantID     int    `gorm:"uniqueIndex:uq_qo_key"`
	ActorID      int    `gorm:"uniqueIndex:uq_qo_key"`
	Action       string `gorm:"size:32;uniqueIndex:uq_qo_key"`
	OperationKey string `gorm:"size:80;uniqueIndex:uq_qo_key"`
	Input        string `gorm:"type:text"`
	Result       string `gorm:"type:text"`
	CreatedAt    int64
}
type QualitySimulation struct {
	ProjectedAtMS     int64  `gorm:"column:projected_at_ms" json:"projected_at_ms"`
	WalletQuota       int64  `json:"wallet_quota,string"`
	MembershipQuota   int64  `json:"membership_quota,string"`
	SubscriptionQuota int64  `json:"subscription_quota,string"`
	ID                string `gorm:"size:40;primaryKey" json:"id"`
	TenantID          int    `json:"-"`
	GroupUID          string `gorm:"column:group_uid;size:40;index" json:"group_uid"`
	Day               string `gorm:"size:10" json:"day"`
	State             string `gorm:"size:24" json:"state"`
	Version           int64  `json:"version,string"`
	PolicyVersion     int64  `json:"policy_version,string"`
	InputDigest       string `gorm:"size:64" json:"-"`
	Count             int    `json:"count"`
	Matched           int    `json:"matched"`
	VerifiedCount     int    `json:"verified_count"`
	ReplayQuota       int64  `json:"replay_quota,string"`
	ReviewCount       int    `json:"review_count"`
	PendingQuota      int64  `json:"pending_quota,string"`
	VerifiedBy        int    `json:"verified_by"`
	VerifiedAtMS      int64  `gorm:"column:verified_at_ms" json:"verified_at_ms"`
}

// The v1 model list is part of the published expansion checksum.
func QualityV1Models() []any {
	return append([]any{&QualitySettings{}, &QualityPolicy{}, &QualityProbe{}, &QualityEvent{}, &QualityRefundItem{}, &QualityStatement{}, &QualityBatch{}, &QualityOutbox{}, &QualityNotification{}, &QualityReview{}, &QualityOperation{}, &QualitySimulation{}, &QualityMailCampaign{}, &QualityMailDelivery{}, &QualityMailAttempt{}}, qualityV1LedgerModels()...)
}

func QualityModels() []any {
	return append(QualityV1Models(), qualityV2LedgerModels()...)
}

func CheckQualityV1Schema(db *gorm.DB) error { return checkQualityTables(db, QualityV1Models()) }
func CheckQualitySchema(db *gorm.DB) error   { return checkQualityTables(db, QualityModels()) }

func checkQualityTables(db *gorm.DB, models []any) error {
	for _, v := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(v); err != nil {
			return err
		}
		var rows []map[string]any
		if err := db.Model(v).Select(stmt.Schema.DBNames).Where("1=0").Find(&rows).Error; err != nil {
			return err
		}
		indexes, err := qualityIndexes(db, stmt.Schema.Table, v)
		if err != nil {
			return err
		}
		if db.Dialector.Name() == "postgres" && len(stmt.Schema.PrimaryFields) > 0 {
			cols := make([]string, 0, len(stmt.Schema.PrimaryFields))
			for _, field := range stmt.Schema.PrimaryFields {
				cols = append(cols, field.DBName)
			}
			if !slices.ContainsFunc(indexes, func(idx gorm.Index) bool {
				primary, ok := idx.PrimaryKey()
				return ok && primary && slices.Equal(idx.Columns(), cols)
			}) {
				return fmt.Errorf("quality primary key missing or mismatched: %s", stmt.Schema.Table)
			}
		}
		for _, want := range stmt.Schema.ParseIndexes() {
			cols := make([]string, 0, len(want.Fields))
			for _, field := range want.Fields {
				cols = append(cols, field.DBName)
			}
			if !slices.ContainsFunc(indexes, func(idx gorm.Index) bool {
				unique, ok := idx.Unique()
				return idx.Name() == want.Name && (want.Class != "UNIQUE" || ok && unique) && slices.Equal(idx.Columns(), cols)
			}) {
				return fmt.Errorf("quality index missing or mismatched: %s", want.Name)
			}
		}
	}
	return nil
}

// Subscription accounting and evidence retention continue on maintenance
// nodes even when detection and guarantee payouts are disabled.
func qualityFundingReady(tx *gorm.DB) bool {
	if tx == nil {
		return false
	}
	for _, db := range []*gorm.DB{qualityDB.Load(), qualityFundingDB.Load()} {
		if db != nil && db == DB && db.Config.ConnPool == tx.Config.ConnPool {
			return true
		}
	}
	return false
}

func InitQuality(db *gorm.DB) error {
	qualityDB.Store(nil)
	qualityFundingDB.Store(nil)
	qualityBridgeDB.Store(nil)
	qualityMaintenanceDB.Store(nil)
	enabled := os.Getenv("KKAI_QUALITY_ENABLED") == "1"
	bridge := os.Getenv("KKAI_QUALITY_V2_BRIDGE") == "1"
	if bridge && (!enabled || db == nil || db.Dialector.Name() != "postgres" || common.BatchUpdateEnabled) {
		return ErrQualityCoverage
	}
	if !enabled {
		if db == nil {
			return nil
		}
		var installed bool
		if db.Dialector.Name() == "postgres" {
			if err := db.Raw(`SELECT pg_catalog.to_regclass('quality_async_fundings') IS NOT NULL
                OR pg_catalog.to_regclass('quality_business_refunds') IS NOT NULL
                OR pg_catalog.to_regclass('quality_dispatch_proofs') IS NOT NULL`).Scan(&installed).Error; err != nil {
				return err
			}
		} else {
			installed = db.Migrator().HasTable(&QualityAsyncFunding{})
		}
		if !installed {
			return nil
		}
	}
	if db == nil || enabled && common.BatchUpdateEnabled {
		return ErrQualityCoverage
	}
	check := CheckQualitySchema
	legacy := false
	if bridge {
		expanded, err := qualityBridgeLayout(db)
		if err != nil {
			return err
		}
		if !expanded {
			legacy = true
			check = CheckQualityV1Schema
		}
	}
	if err := check(db); err != nil {
		return err
	}
	var cfg QualitySettings
	if err := db.First(&cfg, "tenant_id = 0").Error; err != nil {
		return err
	}
	if bridge {
		if !cfg.Paused {
			return ErrQualityCoverage
		}
		qualityMaintenanceDB.Store(db)
		if legacy {
			qualityBridgeDB.Store(db)
		}
	}
	qualityFundingDB.Store(db)
	if enabled {
		qualityDB.Store(db)
	}
	return nil
}

func QualityDay(ms int64) string { return time.UnixMilli(ms).In(QualityZone).Format(time.DateOnly) }

// Resolve the billed name at capture time. An explicit alias decision takes
// precedence and is frozen as a boolean on the original charge.
func QualityModelClass(name string) (bool, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || strings.ContainsAny(name, "*?") {
		return false, ErrQualityCoverage
	}
	if raw := os.Getenv("KKAI_QUALITY_MODEL_ALIASES"); raw != "" {
		var aliases map[string]bool
		if err := common.UnmarshalJsonStr(raw, &aliases); err != nil {
			return false, ErrQualityCoverage
		}
		if g, ok := aliases[name]; ok {
			return g, nil
		}
	}
	name = strings.TrimPrefix(name, "openai/")
	return name == "gpt" || strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-"), nil
}

func QualityAttributionTx(tx *gorm.DB, tenantID int, groupKey, billingModel string) (string, bool, error) {
	if tenantID != 0 {
		return "", false, nil
	}
	var p QualityPolicy
	err := tx.Where("tenant_id = ? AND group_key = ? AND version_slot = 0", tenantID, groupKey).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if p.GroupKey != groupKey {
		return "", false, ErrQualityCoverage
	}
	gpt, err := QualityModelClass(billingModel)
	return p.GroupUID, gpt, err
}

func OpenQualityGapTx(tx *gorm.DB, tenantID int, groupUID, eventID, reason string, startAtMS, endAtMS int64) error {
	r := QualityReview{TenantID: tenantID, GroupUID: groupUID, EventID: eventID, Reason: reason, StartAtMS: startAtMS, EndAtMS: endAtMS, State: "open", Version: 1, ID: common.GetUUID()}
	return upsertQualityReview(tx, r)
}
func upsertQualityReview(tx *gorm.DB, r QualityReview) error {
	var old QualityReview
	err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND charge_id=? AND reason=? AND start_at_ms=?", r.TenantID, r.GroupUID, r.ChargeID, r.Reason, r.StartAtMS).Take(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&r).Error
	}
	if err != nil {
		return err
	}
	if old.State == "recheck" && r.ChargeID != "" {
		old.State = "open"
		old.ResolvedAtMS = 0
		old.Version++
		return tx.Save(&old).Error
	}
	if old.State == "open" && r.EndAtMS > old.EndAtMS {
		old.EndAtMS = r.EndAtMS
		old.Version++
		return tx.Save(&old).Error
	}
	return nil
}

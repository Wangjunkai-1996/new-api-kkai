package model

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrQualityPolicyConflict = ErrQualityConflict
	ErrQualityPolicyInvalid  = ErrQualityInvalid
)

const (
	qualityRule             = "candy-21-v1"
	qualityQuestion         = "candy-v1"
	qualityIntervalMS int64 = 5 * 60 * 1000
)

// Only slot zero is mutable. Positive slots preserve each published rule.
type QualityPolicy struct {
	ID              int64  `gorm:"primaryKey" json:"-"`
	TenantID        int    `gorm:"uniqueIndex:uq_qp_group;uniqueIndex:uq_qp_key" json:"-"`
	GroupUID        string `gorm:"column:group_uid;size:40;uniqueIndex:uq_qp_group;not null" json:"group_uid"`
	GroupKey        string `gorm:"size:180;uniqueIndex:uq_qp_key;not null" json:"group_key"`
	VersionSlot     int64  `gorm:"uniqueIndex:uq_qp_group;uniqueIndex:uq_qp_key" json:"-"`
	PolicyVersion   int64  `json:"policy_version,string"`
	Revision        int64  `json:"revision,string"`
	EffectiveAtMS   int64  `gorm:"column:effective_at_ms" json:"effective_at_ms"`
	ActorID         int    `json:"actor_id"`
	Reason          string `gorm:"type:text" json:"reason"`
	Model           string `gorm:"size:128" json:"model"`
	RuleVersion     string `gorm:"size:32" json:"rule_version"`
	Mode            string `gorm:"size:16" json:"mode"`
	EventID         string `gorm:"size:40" json:"event_id,omitempty"`
	EvidenceState   string `gorm:"size:16" json:"evidence_state"`
	GapSeconds      int64  `json:"gap_seconds"`
	ReviewSeconds   int64  `json:"review_seconds"`
	GapStartMS      int64  `gorm:"column:gap_start_ms" json:"-"`
	GapReason       string `gorm:"size:64" json:"-"`
	LastCheckedAtMS int64  `gorm:"column:last_checked_at_ms" json:"last_checked_at_ms"`
	LastValidAtMS   int64  `gorm:"column:last_valid_at_ms" json:"-"`
	LastStatus      string `gorm:"size:16" json:"last_status"`
	LastTaskRowID   int64  `json:"-"`
}

type QualityProbe struct {
	ID              int64  `gorm:"primaryKey" json:"-"`
	TenantID        int    `gorm:"uniqueIndex:uq_qpr_task;index:idx_qpr_time" json:"-"`
	GroupUID        string `gorm:"column:group_uid;size:40;not null;uniqueIndex:uq_qpr_task;index:idx_qpr_time" json:"group_uid"`
	GroupKey        string `gorm:"size:180" json:"group_key"`
	TaskID          string `gorm:"size:64;uniqueIndex:uq_qpr_task" json:"-"`
	TaskRowID       int64  `json:"-"`
	Runner          string `gorm:"size:128" json:"-"`
	PlannedAtMS     int64  `gorm:"column:planned_at_ms" json:"-"`
	StartedAtMS     int64  `gorm:"column:started_at_ms" json:"-"`
	CheckedAtMS     int64  `gorm:"column:checked_at_ms;index:idx_qpr_time" json:"checked_at_ms"`
	ProbeID         string `gorm:"size:40;uniqueIndex;index:idx_qpr_time" json:"probe_id"`
	PolicyVersion   int64  `json:"policy_version,string"`
	Model           string `gorm:"size:128" json:"model"`
	RuleVersion     string `gorm:"size:32" json:"rule_version"`
	QuestionVersion string `gorm:"size:32" json:"question_version"`
	EventID         string `gorm:"size:40;index" json:"event_id,omitempty"`
	State           string `gorm:"size:16;index" json:"state"`
	Status          string `gorm:"size:16" json:"status"`
	Answer          string `gorm:"type:text" json:"answer,omitempty"`
	ArchiveAnswer   string `gorm:"type:text" json:"-"`
	Reason          string `gorm:"size:64" json:"reason,omitempty"`
}

type QualityEvent struct {
	ID               int64  `gorm:"primaryKey" json:"-"`
	TenantID         int    `gorm:"uniqueIndex:uq_qe_start;index:idx_qe_time" json:"-"`
	GroupUID         string `gorm:"column:group_uid;size:40;not null;uniqueIndex:uq_qe_start;index:idx_qe_time" json:"group_uid"`
	GroupKey         string `gorm:"size:180" json:"group_key"`
	EventID          string `gorm:"size:40;uniqueIndex" json:"event_id"`
	StartProbeID     string `gorm:"size:40;uniqueIndex:uq_qe_start" json:"start_probe_id"`
	EndProbeID       string `gorm:"size:40" json:"end_probe_id,omitempty"`
	PolicyVersion    int64  `json:"policy_version,string"`
	Revision         int64  `json:"revision,string"`
	StartAtMS        int64  `gorm:"column:start_at_ms;index:idx_qe_time" json:"start_at_ms"`
	EndAtMS          int64  `gorm:"column:end_at_ms" json:"end_at_ms"`
	ConfirmedUntilMS int64  `gorm:"column:confirmed_until_ms" json:"confirmed_until_ms"`
	EvidenceState    string `gorm:"size:16" json:"evidence_state"`
}

func qualitySeconds(key string, fallback int64) (int64, error) {
	if raw := os.Getenv("KKAI_QUALITY_PROBE_" + key + "_SECONDS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 300 {
			return 0, ErrQualityInvalid
		}
		return n, nil
	}
	return fallback, nil
}

func (p *QualityPolicy) configureThresholds() error {
	gap, err := qualitySeconds("GAP", 420)
	if err != nil {
		return err
	}
	review, err := qualitySeconds("REVIEW", 900)
	if err != nil || review <= gap {
		return ErrQualityInvalid
	}
	p.GapSeconds, p.ReviewSeconds = gap, review
	return nil
}

func qualityCAS(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrQualityConflict
	}
	return nil
}

func (p *QualityPolicy) save(tx *gorm.DB) error {
	p.Revision++
	if p.ID == 0 {
		return tx.Create(p).Error
	}
	return qualityCAS(tx.Model(&QualityPolicy{}).Where("id=? AND version_slot=0 AND revision=?", p.ID, p.Revision-1).Select("*").Omit("id").Updates(p))
}

func (p *QualityPolicy) publish(tx *gorm.DB, mode string, actor int, reason string, now int64) error {
	if now < p.EffectiveAtMS || now < p.LastCheckedAtMS {
		return ErrQualityConflict
	}
	if mode == "covered" || p.ID == 0 {
		if err := p.configureThresholds(); err != nil {
			return err
		}
	}
	p.Mode, p.ActorID, p.Reason, p.EffectiveAtMS = mode, actor, reason, now
	p.RuleVersion = qualityRule
	p.PolicyVersion++
	if err := p.save(tx); err != nil {
		return err
	}
	history := *p
	history.ID, history.VersionSlot = 0, p.PolicyVersion
	return tx.Create(&history).Error
}

var qualityOptions = []string{"AutoGroupProfiles", "GroupCandyModels", "GroupRatio", "group_ratio_setting.group_ratio"}

func qualityOptionChange(values map[string]string) bool {
	for key := range values {
		for _, name := range qualityOptions {
			if strings.EqualFold(key, name) {
				return true
			}
		}
	}
	return false
}

// All writers lock the same option rows before current policy rows. The request
// cache can lag another instance and must never authorize an active target.
func qualityTargetsTx(tx *gorm.DB, overrides map[string]string) (map[string]string, error) {
	var rows []Option
	if err := lockForUpdate(tx).Where(map[string]any{"key": qualityOptions}).Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).Find(&rows).Error; err != nil {
		return nil, err
	}
	options := make(map[string]string)
	for _, row := range rows {
		options[row.Key] = row.Value
	}
	for key, value := range overrides {
		for _, name := range qualityOptions {
			if strings.EqualFold(key, name) && key != name {
				return nil, ErrQualityInvalid
			}
		}
		options[key] = value
	}
	ratios := ratio_setting.GetGroupRatioCopy()
	profiles := setting.GetAutoGroupProfilesCopy()
	targets := map[string]string{}
	for _, key := range []string{"GroupRatio", "group_ratio_setting.group_ratio"} {
		if raw, ok := options[key]; ok {
			var parsed map[string]float64
			if common.UnmarshalJsonStr(raw, &parsed) != nil || parsed == nil {
				return nil, ErrQualityInvalid
			}
			if _, both := options["GroupRatio"]; both && key != "GroupRatio" {
				for group := range ratios {
					if _, ok := parsed[group]; !ok {
						delete(ratios, group)
					}
				}
			} else {
				ratios = parsed
			}
		}
	}
	if raw, ok := options["AutoGroupProfiles"]; ok {
		profiles = map[string][]string{}
		if strings.TrimSpace(raw) != "" && (common.UnmarshalJsonStr(raw, &profiles) != nil || profiles == nil) {
			return nil, ErrQualityInvalid
		}
	}
	if raw, ok := options[GroupCandyModelsOption]; ok && (common.UnmarshalJsonStr(raw, &targets) != nil || targets == nil) {
		return nil, ErrQualityInvalid
	}
	for group, name := range targets {
		_, auto := profiles[group]
		_, physical := ratios[group]
		if auto || !physical || group == "" || group == "auto" || group == common.CustomTokenGroup || !candyGPTModel.MatchString(name) {
			if _, explicit := overrides[GroupCandyModelsOption]; explicit {
				return nil, ErrQualityInvalid
			}
			delete(targets, group)
		}
	}
	// An explicit selection is validated against the same transaction snapshot
	// as a simultaneous pricing change. Disabled channels may remain configured.
	if _, changed := overrides[GroupCandyModelsOption]; changed && len(targets) > 0 {
		var configured []Ability
		if err := tx.Select("group", "model").Where(map[string]any{"group": slices.Sorted(maps.Keys(targets))}).Find(&configured).Error; err != nil {
			return nil, err
		}
		unmatched := maps.Clone(targets)
		for _, a := range configured {
			if name, ok := unmatched[a.Group]; ok && name == a.Model {
				delete(unmatched, a.Group)
			}
		}
		if len(unmatched) > 0 {
			return nil, ErrQualityInvalid
		}
	}
	return targets, nil
}

func EnsureQualityPoliciesTx(tx *gorm.DB, tenantID int, nowMS int64) error {
	return reconcileQualityTx(tx, tenantID, nowMS, nil)
}

func reconcileQualityTx(tx *gorm.DB, tenantID int, now int64, overrides map[string]string) error {
	return reconcileQualityCatalogTx(tx, tenantID, now, overrides, nil)
}

func reconcileQualityCatalogTx(tx *gorm.DB, tenantID int, now int64, overrides map[string]string, alerts *[]QualityPolicy) error {
	if tenantID != int(PlatformTenantID) || now <= 0 {
		return ErrQualityInvalid
	}
	targets, err := qualityTargetsTx(tx, overrides)
	if err != nil {
		return err
	}
	var policies []QualityPolicy
	if err := lockForUpdate(tx).Where("tenant_id=? AND version_slot=0", tenantID).Order("group_uid").Find(&policies).Error; err != nil {
		return err
	}
	// Fetch active probes once per sweep instead of visiting the entire
	// archive separately for every historical group.
	var pending []QualityProbe
	if err := lockForUpdate(tx).Where("tenant_id=? AND state=?", tenantID, "running").Order("group_uid, id").Find(&pending).Error; err != nil {
		return err
	}
	byGroup := map[string][]QualityProbe{}
	for _, probe := range pending {
		byGroup[probe.GroupUID] = append(byGroup[probe.GroupUID], probe)
	}
	for i := range policies {
		p := &policies[i]
		model := targets[p.GroupKey]
		delete(targets, p.GroupKey)
		prior := p.EvidenceState
		if err := p.reconcile(tx, now, model, byGroup[p.GroupUID], overrides != nil); err != nil {
			return err
		}
		if alerts != nil && prior != p.EvidenceState && p.EvidenceState != "ok" {
			*alerts = append(*alerts, *p)
		}
	}
	for _, group := range slices.Sorted(maps.Keys(targets)) {
		name := targets[group]
		p := QualityPolicy{TenantID: tenantID, GroupKey: group, GroupUID: common.GetUUID(), Model: name, EvidenceState: "ok"}
		if err := p.publish(tx, "off", 0, "target_created", now); err != nil {
			return err
		}
	}
	return nil
}

func (p *QualityPolicy) reconcile(tx *gorm.DB, now int64, model string, pending []QualityProbe, editing bool) error {
	running, err := p.sweepPending(tx, now, pending)
	if err != nil {
		return err
	}
	if p.Model == model && p.RuleVersion == qualityRule {
		return nil
	}
	if running {
		return ErrQualityConflict
	}
	if p.Mode != "off" {
		if editing {
			return ErrQualityConflict
		}
		if p.EvidenceState == "review" && p.GapStartMS > 0 {
			return nil
		}
		if err := p.gap(tx, "target_changed", now, "review"); err != nil {
			return err
		}
		if err := p.updateEvent(tx, nil); err != nil {
			return err
		}
		if err := p.save(tx); err != nil {
			return err
		}
		return nil
	}
	p.Model = model
	p.LastStatus, p.LastCheckedAtMS, p.LastValidAtMS, p.LastTaskRowID = "", 0, 0, 0
	return p.publish(tx, "off", 0, "target_changed", now)
}

func ChangeQualityPolicyTx(tx *gorm.DB, tenantID int, groupUID, action string, expectedVersion int64, actorID int, reason string, nowMS int64) (*QualityPolicy, error) {
	if actorID <= 0 || groupUID == "" || tenantID != int(PlatformTenantID) || nowMS <= 0 {
		return nil, ErrQualityInvalid
	}
	targets, err := qualityTargetsTx(tx, nil)
	if err != nil {
		return nil, err
	}
	p, err := lockQualityPolicy(tx, tenantID, groupUID)
	if err != nil {
		return nil, err
	}
	if p.PolicyVersion != expectedVersion {
		return nil, ErrQualityConflict
	}
	running, err := p.sweep(tx, nowMS)
	if err != nil {
		return nil, err
	}
	if running {
		return nil, ErrQualityConflict
	}
	mode := "off"
	switch action {
	case "enable":
		if p.Mode != "off" || p.Model == "" || targets[p.GroupKey] != p.Model || p.RuleVersion != qualityRule {
			return nil, ErrQualityInvalid
		}
		active, err := ActiveQualityTargets(tx, []QualityPolicy{*p})
		if err != nil {
			return nil, err
		}
		if !active[p.GroupKey] {
			return nil, ErrQualityCoverage
		}
		mode = "covered"
		p.LastCheckedAtMS, p.LastValidAtMS, p.LastTaskRowID, p.LastStatus = 0, 0, 0, ""
	case "disable":
		if p.Mode != "covered" {
			return p, nil
		}
		if p.EventID != "" {
			mode = "closing"
		} else if err := p.closeGap(tx, nowMS); err != nil {
			return nil, err
		}
	default:
		return nil, ErrQualityInvalid
	}
	if err := p.publish(tx, mode, actorID, strings.TrimSpace(reason), nowMS); err != nil {
		return nil, err
	}
	return p, nil
}

func lockQualityPolicy(tx *gorm.DB, tenantID int, uid string) (*QualityPolicy, error) {
	var p QualityPolicy
	err := lockForUpdate(tx).Where("tenant_id=? AND group_uid=? AND version_slot=0", tenantID, uid).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && p.GroupUID != uid {
		return nil, ErrQualityInvalid
	}
	return &p, err
}

func guardQualityOptionsTx(tx *gorm.DB, values map[string]string) error {
	if !QualityReady() || !qualityOptionChange(values) {
		return nil
	}
	return reconcileQualityTx(tx, int(PlatformTenantID), time.Now().UnixMilli(), values)
}

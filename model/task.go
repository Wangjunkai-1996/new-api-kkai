package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

type TaskExecutionSnapshot struct {
	RequestID   string              `json:"request_id,omitempty"`
	RequestPath string              `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginSnapshot `json:"task_plugin,omitempty"`
}

type TaskPluginSnapshot struct {
	Key        string                    `json:"key"`
	Name       string                    `json:"name"`
	Version    string                    `json:"version"`
	Author     *TaskPluginAuthorSnapshot `json:"author,omitempty"`
	APIVersion int                       `json:"api_version"`
	Generation uint64                    `json:"generation"`
}

type TaskPluginAuthorSnapshot struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

func (row *Task) BeforeCreate(tx *gorm.DB) error {
	return snapshotUserTenant(tx, row.UserId, &row.TenantID)
}

type Task struct {
	TenantID   int64                 `json:"-" gorm:"type:bigint;not null;default:0;index"`
	ID         int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT"`
	CreatedAt  int64                 `json:"created_at" gorm:"index"`
	UpdatedAt  int64                 `json:"updated_at"`
	TaskID     string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform   constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId     int                   `json:"user_id" gorm:"index"`
	Group      string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId  int                   `json:"channel_id" gorm:"index"`
	Quota      int                   `json:"quota"`
	Action     string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status     TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason string                `json:"fail_reason"`
	SubmitTime int64                 `json:"submit_time" gorm:"index"`
	StartTime  int64                 `json:"start_time" gorm:"index"`
	FinishTime int64                 `json:"finish_time" gorm:"index"`
	Progress   string                `json:"progress" gorm:"type:varchar(20);index"`
	Properties Properties            `json:"properties" gorm:"type:json"`
	Username   string                `json:"username,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val interface{}) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	b, err := common.Marshal(m)
	return string(b), err
}

type TaskPrivateData struct {
	StudioSpecificationVersion int                                `json:"studio_specification_version,omitempty"`
	Failure                    *TaskFailureSnapshot               `json:"failure,omitempty"`
	VideoPosters               map[string]TaskVideoPosterSnapshot `json:"video_posters,omitempty"`
	RequestPolicy              json.RawMessage                    `json:"request_policy,omitempty"`
	Execution                  *TaskExecutionSnapshot             `json:"execution,omitempty"`
	Key                        string                             `json:"key,omitempty"`
	// CredentialDigest binds polling and artifact access to the credential that
	// the accepted submission actually used without persisting that credential.
	CredentialDigest    string          `json:"credential_digest,omitempty"`
	UpstreamTaskID      string          `json:"upstream_task_id,omitempty"`    // 上游真实 task ID
	ResultURL           string          `json:"result_url,omitempty"`          // 任务成功后的结果 URL（视频地址等）
	ArchiveSource       string          `json:"archive_source,omitempty"`      // 仅供内部资产归档读取，可能是临时 URL 或 data URI
	AssetHostedResult   bool            `json:"asset_hosted_result,omitempty"` // 结果由资产系统托管，禁止通用 Task 出口暴露或代理
	ResponsesBackground bool            `json:"responses_background,omitempty"`
	PluginState         json.RawMessage `json:"plugin_state,omitempty"`
	PollFailures        int             `json:"poll_failures,omitempty"`
	ResultDiscarded     bool            `json:"result_discarded,omitempty"`
	// SubmissionInline is frozen from the submit response, never from later polling.
	SubmissionInline bool `json:"submission_inline,omitempty"`
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource  string              `json:"billing_source,omitempty"`  // "wallet" 或 "subscription"
	SubscriptionId int                 `json:"subscription_id,omitempty"` // 订阅 ID，用于订阅退款
	TokenId        int                 `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	NodeName       string              `json:"node_name,omitempty"`       // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	BillingContext *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）
	// CredentialAccount is the account of the plugin credential that
	// submitted the task, which polls the task and fetches its content.
	CredentialAccount string `json:"credential_account,omitempty"`
	// RequestPlugins is set when a request plugin instance may report the
	// task: the task reports once, at its final state.
	RequestPlugins *TaskRequestPlugins `json:"request_plugins,omitempty"`
	BillingState   string              `json:"billing_state,omitempty"`
	TokenQuota     int                 `json:"token_quota,omitempty"`
	TokenBilling   bool                `json:"token_billing,omitempty"`
	RecoveryAt     int64               `json:"billing_recovery_at,omitempty"`
	TargetQuota    *int                `json:"billing_target_quota,omitempty"`
	// Retained after settlement so a late submission adjustment cannot replace the final charge.
	CompletionCharge           *TaskCompletionCharge    `json:"billing_completion_charge,omitempty"`
	BillingRevision            int64                    `json:"billing_revision,omitempty"`
	AccountingState            string                   `json:"accounting_state,omitempty"`
	AccountingQuota            int                      `json:"accounting_quota,omitempty"`
	AccountingRequired         bool                     `json:"accounting_required,omitempty"`
	AccountingContext          *TaskAccountingContext   `json:"accounting_context,omitempty"`
	MembershipBillingRequestID string                   `json:"membership_billing_request_id,omitempty"`
	MembershipPricing          *types.MembershipPricing `json:"membership_pricing,omitempty"`
	MembershipAssessedQuota    int64                    `json:"membership_assessed_quota,omitempty"`
	MembershipExcessQuota      int64                    `json:"membership_excess_quota,omitempty"`
	MembershipCompletionQuota  *int                     `json:"membership_completion_quota,omitempty"`
}

// CredentialDigest returns the stable identifier used to resolve a channel
// credential after reordering. The digest of an empty key identifies a
// keyless submission and differs from a legacy row without a binding.
func CredentialDigest(key string) string {
	return hex.EncodeToString(common.Sha256Raw([]byte(key)))
}

// ResolveChannelCredential finds the credential bound to this task in the
// current channel configuration. A digest always takes precedence over the
// legacy plaintext key, so a retry cannot accidentally poll with an earlier
// attempt's credential.
func (t *Task) ResolveChannelCredential(channel *Channel) (string, bool) {
	if t == nil || channel == nil {
		return "", false
	}
	if account := t.PrivateData.CredentialAccount; account != "" && channel.Type == constant.ChannelTypeTaskPlugin {
		// A refreshed line changes the digest. Only the submitting account
		// may take its place, even when keys have been reordered.
		for _, line := range strings.Split(channel.Key, "\n") {
			if credential, ok := jsplugin.ParseCredential(line); ok && credential.AccountID == account && credential.Plugin == channel.GetSetting().TaskPluginKey {
				return line, true
			}
		}
		return "", false
	}
	digest := t.PrivateData.CredentialDigest
	if digest == "" && t.PrivateData.Key != "" {
		return t.PrivateData.Key, true
	}
	if !channel.ChannelInfo.IsMultiKey {
		if digest == "" || CredentialDigest(channel.Key) == digest {
			return channel.Key, true
		}
		return "", false
	}
	// Read only the configured key list. Other fields on cached channels
	// (including the round-robin cursor) can change during dispatch.
	keys := (&Channel{Key: channel.Key}).GetKeys()
	if digest == "" && len(keys) == 1 && strings.TrimSpace(keys[0]) != "" {
		return keys[0], true
	}
	for _, key := range keys {
		if key != "" && CredentialDigest(key) == digest {
			return key, true
		}
	}
	return "", false
}

// TaskRequestPlugins keeps the submission audit for the billing outbox
// and the data needed by any matching report hooks.
type TaskRequestPlugins struct {
	// Instances are the ids of the report instances that matched.
	Instances   []string `json:"instances"`
	Format      string   `json:"format"`
	ChannelType int      `json:"channel_type,omitempty"`
	Attempt     int      `json:"attempt,omitempty"`
	Username    string   `json:"username,omitempty"`
	TokenName   string   `json:"token_name,omitempty"`
	// StartedAt is when the submission started, in Unix milliseconds.
	StartedAt int64 `json:"started_at"`
	// Request is the client body as a report shows it, inline media
	// replaced by references; null when it is not JSON or too large.
	Request json.RawMessage           `json:"request,omitempty"`
	Media   []jsplugin.TransformMedia `json:"media,omitempty"`
	// Record is the submission's public record.
	Record []commonRelay.RequestPluginRecord `json:"record,omitempty"`
	// Steps are visible only in the administrator's billing audit.
	Steps []commonRelay.RequestPluginStep `json:"steps,omitempty"`
}

type TaskCompletionCharge struct {
	Quota  int                `json:"quota"`
	Reason string             `json:"reason"`
	Clamp  *common.QuotaClamp `json:"clamp,omitempty"`
}

func (t *Task) ResultRetrievable() bool {
	return t != nil && !t.PrivateData.ResultDiscarded
}

const (
	TaskAccountingStatePending       = "pending"
	TaskAccountingStateStatsRecorded = "stats_recorded"
	TaskAccountingStateCompleted     = "completed"
)

// TaskAccountingContext freezes request-scoped values needed by asynchronous
// accounting after the originating HTTP request has ended.
type TaskAccountingContext struct {
	RequestPath       string             `json:"request_path,omitempty"`
	Username          string             `json:"username,omitempty"`
	TokenName         string             `json:"token_name,omitempty"`
	HasUserGroupRatio bool               `json:"has_user_group_ratio,omitempty"`
	UserGroupRatio    float64            `json:"user_group_ratio,omitempty"`
	QuotaClamp        *common.QuotaClamp `json:"quota_clamp,omitempty"`
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	TieredSnapshot  *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
	ModelPrice      float64                      `json:"model_price,omitempty"`       // 模型单价
	GroupRatio      float64                      `json:"group_ratio,omitempty"`       // 分组倍率
	ModelRatio      float64                      `json:"model_ratio,omitempty"`       // 模型倍率
	OtherRatios     map[string]float64           `json:"other_ratios,omitempty"`      // 附加倍率（时长、分辨率等）
	OriginModelName string                       `json:"origin_model_name,omitempty"` // 模型名称，必须为OriginModelName
	PerCallBilling  bool                         `json:"per_call_billing,omitempty"`  // 按次计费：跳过轮询阶段的差额结算
	MaxQuota        *int                         `json:"max_quota,omitempty"`
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		if t.Status == TaskStatusFailure && common.PublicErrorText(t.PrivateData.ResultURL) != t.PrivateData.ResultURL {
			return ""
		}
		return t.PrivateData.ResultURL
	}
	if t.HasLegacyResultURL() {
		return t.FailReason
	}
	return ""
}

func (t *Task) HasLegacyResultURL() bool {
	if t.Status == TaskStatusFailure {
		return false
	}
	scheme, rest, ok := strings.Cut(strings.TrimSpace(t.FailReason), ":")
	return ok && (strings.EqualFold(scheme, "data") || strings.HasPrefix(rest, "//") &&
		(strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "http")))
}

// Older successful tasks use FailReason for their result URL.
// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func (p *TaskPrivateData) Scan(val interface{}) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	if p.ResultDiscarded {
		// A plugin can return the inline image itself as the result URL.
		// The submit presenter and report still have the in-memory result.
		p.ResultURL = ""
	}
	if p.StudioSpecificationVersion == 0 && p.Key == "" && p.CredentialDigest == "" && p.CredentialAccount == "" && p.RequestPlugins == nil && p.UpstreamTaskID == "" && p.ResultURL == "" && p.ArchiveSource == "" &&
		!p.AssetHostedResult && p.Execution == nil && !p.ResponsesBackground && len(p.PluginState) == 0 &&
		p.PollFailures == 0 && len(p.RequestPolicy) == 0 && !p.ResultDiscarded && p.BillingSource == "" && p.SubscriptionId == 0 &&
		p.TokenId == 0 && p.NodeName == "" && p.BillingContext == nil && p.BillingState == "" &&
		p.TokenQuota == 0 && !p.TokenBilling && p.RecoveryAt == 0 && p.TargetQuota == nil &&
		p.BillingRevision == 0 && p.CompletionCharge == nil && p.AccountingState == "" && p.AccountingQuota == 0 && !p.AccountingRequired &&
		p.AccountingContext == nil && p.Failure == nil && len(p.VideoPosters) == 0 {
		return nil, nil
	}
	b, err := common.Marshal(p)
	return string(b), err
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeGemini ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeVertexAi {
			privateData.Key = relayInfo.ChannelMeta.ApiKey
		}
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeTaskPlugin {
			if credential, ok := jsplugin.ParseCredential(relayInfo.ChannelMeta.ApiKey); ok {
				privateData.CredentialAccount = credential.AccountID
			}
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB.Where("user_id = ?", userId)

	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Omit("channel_id", "data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

// unfinishedTasks keeps tasks whose status is neither FAILURE nor SUCCESS.
// It writes the condition as the ranges around the two terminal statuses
// (FAILURE sorts before SUCCESS), so the database reads only unfinished rows
// from the status index instead of scanning every finished task.
func unfinishedTasks(tx *gorm.DB) *gorm.DB {
	return tx.Where("status < ? OR (status > ? AND status < ?) OR status > ?",
		TaskStatusFailure, TaskStatusFailure, TaskStatusSuccess, TaskStatusSuccess)
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := DB.Scopes(unfinishedTasks).Where("status != ?", TaskStatusUnknown).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// Upstream progress may reach 100% before a terminal state. UNKNOWN/100%
// denotes a local hold for manual review and must not be polled blindly.
func pollableTasks() *gorm.DB {
	return DB.Model(&Task{}).Scopes(unfinishedTasks).
		Where("(status != ? OR progress != ?)", TaskStatusUnknown, "100%")
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	var err error
	// Upstream progress can reach 100% before the task enters a terminal state.
	err = pollableTasks().Limit(limit).Order("id").Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedSyncTasks reports whether at least one async (Suno/video) task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the async_task_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedSyncTasks() bool {
	var id int64
	err := pollableTasks().
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("task_id = ?", taskId).First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskIds(userId int, taskIds []any) ([]*Task, error) {
	if len(taskIds) == 0 {
		return nil, nil
	}
	var task []*Task
	var err error
	err = DB.Where("user_id = ? and task_id in (?)", userId, taskIds).
		Find(&task).Error
	if err != nil {
		return nil, err
	}
	return task, nil
}

// GetByTaskIdsForPlatforms applies both ownership and platform checks when a
// protocol request resolves a batch of public tasks.
func GetByTaskIdsForPlatforms(userID int, platforms []constant.TaskPlatform, taskIDs []string) ([]*Task, error) {
	if len(platforms) == 0 || len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []*Task
	if err := DB.Where("user_id = ? AND platform IN ? AND task_id IN ?", userID, platforms, taskIDs).Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTaskForProtocolObservation reloads a public task through the ownership
// boundary used by long-lived plugin protocol observers.
func GetTaskForProtocolObservation(ctx context.Context, userID int, platform constant.TaskPlatform, taskID string) (*Task, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var task Task
	err := DB.WithContext(ctx).Where("user_id = ? AND platform = ? AND task_id = ?", userID, platform, taskID).First(&task).Error
	exists, err := RecordExist(err)
	if err != nil || !exists {
		return nil, exists, err
	}
	return &task, true, nil
}

func (Task *Task) Insert() error {
	var err error
	err = DB.Create(Task).Error
	return err
}

type TaskSnapshot struct {
	PluginState   json.RawMessage
	Status        TaskStatus
	Progress      string
	SubmitTime    int64
	StartTime     int64
	FinishTime    int64
	FailReason    string
	ResultURL     string
	ArchiveSource string
	Data          json.RawMessage
}

type taskSnapshot = TaskSnapshot

func (s TaskSnapshot) Equal(other TaskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.SubmitTime == other.SubmitTime &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		s.ArchiveSource == other.ArchiveSource &&
		bytes.Equal(s.PluginState, other.PluginState) &&
		bytes.Equal(s.Data, other.Data)
}

func (t *Task) Snapshot() TaskSnapshot {
	return TaskSnapshot{
		Status:        t.Status,
		Progress:      t.Progress,
		SubmitTime:    t.SubmitTime,
		StartTime:     t.StartTime,
		FinishTime:    t.FinishTime,
		FailReason:    t.FailReason,
		ResultURL:     t.PrivateData.ResultURL,
		ArchiveSource: t.PrivateData.ArchiveSource,
		PluginState:   append(json.RawMessage(nil), t.PrivateData.PluginState...),
		Data:          t.Data,
	}
}

func (s TaskSnapshot) Allows(next TaskSnapshot) bool {
	if (s.Status == TaskStatusSuccess || s.Status == TaskStatusFailure) && next.Status != s.Status {
		return false
	}
	if s.Status != next.Status {
		return true
	}
	currentProgress, currentOK := taskProgressPercent(s.Progress)
	nextProgress, nextOK := taskProgressPercent(next.Progress)
	return !currentOK || !nextOK || nextProgress >= currentProgress
}

func taskProgressPercent(progress string) (int, bool) {
	value := strings.TrimSpace(progress)
	if !strings.HasSuffix(value, "%") {
		return 0, false
	}
	percent, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(value, "%")))
	if err != nil || percent < 0 || percent > 100 {
		return 0, false
	}
	return percent, true
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

func (t *Task) UpdateQuota() error {
	return DB.Model(t).Update("quota", t.Quota).Error
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	result := DB.Model(t).Where("status = ?", fromStatus).Select("*").Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdate performs an unconditional bulk UPDATE by upstream task_id strings.
// Same caveats as TaskBulkUpdateByID — no CAS guard.
func TaskBulkUpdate(taskIds []string, params map[string]any) error {
	if len(taskIds) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("task_id in (?)", taskIds).
		Updates(params).Error
}

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{}).Where("user_id = ?", userId)
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	if t.Status == TaskStatusSuccess {
		if t.FinishTime != 0 {
			openAIVideo.CompletedAt = t.FinishTime
		} else {
			openAIVideo.CompletedAt = t.UpdatedAt
		}
	}
	if resultURL := t.PublicResultURL(); resultURL != "" {
		openAIVideo.SetMetadata("url", resultURL)
	}
	return openAIVideo
}

// GetUniqueByOnlyTaskId resolves a public task identifier only when exactly one
// row owns it. Historical task identifiers were not globally unique, so
// capability-based reads must fail closed instead of selecting an arbitrary
// tenant's row.
func GetUniqueByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("task_id = ?", taskId).Order("id").Limit(2).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	if len(tasks) != 1 {
		return nil, false, nil
	}
	return tasks[0], true, nil
}

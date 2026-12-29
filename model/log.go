package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"gorm.io/gorm"
)

func applyExplicitLogTextFilter(tx *gorm.DB, column string, value string) (*gorm.DB, error) {
	if value == "" {
		return tx, nil
	}
	if strings.Contains(value, "%") {
		condition, pattern, err := buildLogLikeCondition(column, value)
		if err != nil {
			return nil, err
		}
		return tx.Where(condition, pattern), nil
	}
	return tx.Where(column+" = ?", value), nil
}

func buildLogLikeCondition(column string, value string) (string, string, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		pattern, err := sanitizeClickHouseLikePattern(value)
		if err != nil {
			return "", "", err
		}
		return column + " LIKE ?", pattern, nil
	}

	pattern, err := sanitizeLikePattern(value)
	if err != nil {
		return "", "", err
	}
	return column + " LIKE ? ESCAPE '!'", pattern, nil
}

func sanitizeClickHouseLikePattern(input string) (string, error) {
	input = strings.ReplaceAll(input, `\`, `\\`)
	input = strings.ReplaceAll(input, `_`, `\_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}
	return input, nil
}

// Filter before counting and pagination, using the stored top-level source so
// nested diagnostics or JSON-looking strings cannot change a log's source.
func applyLogBillingSourceFilter(tx *gorm.DB, source string) (*gorm.DB, error) {
	if source == "" {
		return tx, nil
	}
	if source != MembershipSource && source != MembershipWalletSource {
		return nil, errors.New("invalid billing_source")
	}
	var sourceExpr string
	switch common.LogDatabaseType() {
	case common.DatabaseTypeSQLite:
		sourceExpr = "json_extract(COALESCE(NULLIF(logs.other, ''), '{}'), '$.billing_source')"
	case common.DatabaseTypeMySQL:
		sourceExpr = "JSON_UNQUOTE(JSON_EXTRACT(COALESCE(NULLIF(logs.other, ''), '{}'), '$.billing_source'))"
	case common.DatabaseTypePostgreSQL:
		sourceExpr = "(COALESCE(NULLIF(logs.other, ''), '{}')::json ->> 'billing_source')"
	case common.DatabaseTypeClickHouse:
		sourceExpr = "JSONExtractString(logs.other, 'billing_source')"
	default:
		return nil, errors.New("unsupported log database for billing_source")
	}
	tx = tx.Where("logs.type = ?", LogTypeConsume)
	if source == MembershipSource {
		return tx.Where(sourceExpr+" = ?", MembershipSource), nil
	}
	// Wallet usage predates source snapshots. Empty legacy sources are wallet;
	// explicit subscriptions and unknown future sources must remain excluded.
	return tx.Where("COALESCE("+sourceExpr+", '') IN ?", []string{"", MembershipWalletSource, ImageMembershipWalletSource}), nil
}

type Log struct {
	QualityRef        *QualityLogRef `gorm:"-" json:"quality_ref,omitempty"`
	TenantID          int64          `json:"-" gorm:"type:bigint;not null;default:0;index"`
	Id                int            `json:"id" gorm:"index:idx_created_at_id,priority:2;index:idx_user_id_id,priority:2"`
	UserId            int            `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1"`
	CreatedAt         int64          `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:1;index:idx_created_at_type"`
	Type              int            `json:"type" gorm:"index:idx_created_at_type"`
	Content           string         `json:"content"`
	Username          string         `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	TokenName         string         `json:"token_name" gorm:"index;default:''"`
	ModelName         string         `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota             int            `json:"quota" gorm:"default:0"`
	PromptTokens      int            `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens  int            `json:"completion_tokens" gorm:"default:0"`
	UseTime           int            `json:"use_time" gorm:"default:0"`
	IsStream          bool           `json:"is_stream"`
	ChannelId         int            `json:"channel" gorm:"index"`
	ChannelName       string         `json:"channel_name" gorm:"->"`
	TokenId           int            `json:"token_id" gorm:"default:0;index"`
	Group             string         `json:"group" gorm:"index"`
	Ip                string         `json:"ip" gorm:"index;default:''"`
	RequestId         string         `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	UpstreamRequestId string         `json:"upstream_request_id,omitempty" gorm:"type:varchar(128);index:idx_logs_upstream_request_id;default:''"`
	Other             string         `json:"other"`
	QuotaEpoch        string         `json:"quota_epoch,omitempty" gorm:"-"`
	PricingEpoch      string         `json:"pricing_epoch,omitempty" gorm:"-"`
	OriginalQuota     *int           `json:"original_quota,omitempty" gorm:"-"`
	TaskRefundedQuota int            `json:"task_refunded_quota,omitempty" gorm:"-"`

	TenantSettlement *TenantLogSettlement `json:"tenant_settlement,omitempty" gorm:"-"`
}

// TenantLogSettlement is a live read projection, never a persisted log snapshot.
type TenantLogSettlement struct {
	Status        string `json:"status"`
	ReservedQuota int64  `json:"reserved_quota"`
	ActualQuota   int64  `json:"actual_quota"`
}

func projectLogBilling(logs []*Log) error {
	if err := normalizeLogCreditEpoch(logs); err != nil {
		return err
	}
	if err := projectTenantLogSettlements(logs); err != nil {
		return err
	}
	return projectTaskLogRefunds(logs)
}

func projectTenantLogSettlements(logs []*Log) error {
	requestIDs := make([]string, 0, len(logs))
	tenantIDs := types.NewSet[int64]()
	for _, entry := range logs {
		entry.TenantSettlement = nil
		if entry.TenantID > PlatformTenantID && entry.Type == LogTypeConsume && entry.RequestId != "" {
			requestIDs = append(requestIDs, entry.RequestId)
			tenantIDs.Add(entry.TenantID)
		}
	}
	if len(requestIDs) == 0 {
		return nil
	}
	// LOG_DB may be a separate database (including ClickHouse). Read the main
	// ledger once per page, then match all ownership fields before projecting.
	var records []TenantConsumption
	if err := DB.Select("request_id", "tenant_id", "customer_id", "status", "reserved_quota", "actual_quota").
		Where("tenant_id IN ? AND request_id IN ?", tenantIDs.Items(), requestIDs).Find(&records).Error; err != nil {
		return err
	}
	byRequest := make(map[string]TenantConsumption, len(records))
	for _, record := range records {
		byRequest[record.RequestID] = record
	}
	for _, entry := range logs {
		record, exists := byRequest[entry.RequestId]
		if !exists || entry.Type != LogTypeConsume || record.TenantID != entry.TenantID || record.CustomerID != entry.UserId {
			continue
		}
		switch record.Status {
		case "reserved", "settlement_pending", "settled", "refund_pending", "refunded":
			entry.TenantSettlement = &TenantLogSettlement{Status: record.Status, ReservedQuota: record.ReservedQuota, ActualQuota: record.ActualQuota}
		}
	}
	return nil
}

// Historical pricing snapshots remain untouched. Only the response's quota
// is normalized; original_quota and pricing_epoch retain its provenance.
func normalizeLogCreditEpoch(logs []*Log) error {
	epoch, err := common.CurrentCreditEpoch()
	if err != nil || epoch == nil {
		return err
	}
	if _, ok := epoch.LegacyMaxIDs["logs"]; !ok {
		return common.ErrCreditEpochInvalid
	}
	for _, entry := range logs {
		if entry.QuotaEpoch != "" {
			continue
		}
		entry.QuotaEpoch = common.CreditEpochUSD
		entry.PricingEpoch = common.CreditEpochUSD
		if epoch.IsLegacy("logs", int64(entry.Id)) {
			original := entry.Quota
			entry.OriginalQuota = &original
			entry.Quota = common.QuotaFromDecimal(decimal.NewFromInt(common.LegacyCreditToUSD(int64(original))))
			entry.PricingEpoch = common.CreditEpochLegacy
		}
	}
	return nil
}

// don't use iota, avoid change log type value
const (
	LogTypeUnknown   = 0
	LogTypeTopup     = 1
	LogTypeConsume   = 2
	LogTypeManage    = 3
	LogTypeSystem    = 4
	LogTypeError     = 5
	LogTypeRefund    = 6
	LogTypeLogin     = 7
	LogTypeCancelled = 8
)

func ensureLogRequestId(log *Log) {
	if log != nil && log.RequestId == "" {
		log.RequestId = common.NewRequestId()
	}
}

func createLog(log *Log) error {
	ensureLogRequestId(log)
	if err := snapshotUserTenant(DB, log.UserId, &log.TenantID); err != nil {
		return err
	}
	return LOG_DB.Create(log).Error
}

func clickHouseLogOrder(prefix string) string {
	return prefix + "created_at desc, " + prefix + "request_id desc"
}

func assignDisplayLogIds(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].Id = startIdx + i + 1
	}
}

func (log *Log) formatForViewer(visibility logOtherVisibility, tenantCustomer bool) {
	if log.Type == LogTypeError || log.Type == LogTypeRefund {
		log.Content = common.PublicErrorText(log.Content)
	}
	log.Other = common.PublicErrorFieldsJSON(formatLogOtherJSON(log.Other, visibility, tenantCustomer))
}

func formatUserLogs(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].ChannelName = ""
		tenantCustomer := logs[i].TenantID > PlatformTenantID
		if tenantCustomer {
			logs[i].ChannelId = 0
		}
		logs[i].formatForViewer(logOtherVisibilityUser, tenantCustomer)
	}
	assignDisplayLogIds(logs, startIdx)
}

// FormatAdminLogs removes root-only diagnostics while retaining operational
// admin_info. Root callers must not pass their results through this formatter.
func FormatAdminLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityAdmin, false)
	}
}

// FormatRootLogs normalizes legacy metadata into the current scoped shape
// without removing root-only diagnostics.
func FormatRootLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityRoot, false)
	}
}

func GetLogByTokenId(tokenId int) (logs []*Log, err error) {
	order := "id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	err = LOG_DB.Model(&Log{}).Where("token_id = ?", tokenId).Order(order).Limit(common.MaxRecentItems).Find(&logs).Error
	if err != nil {
		return nil, err
	}
	if err = projectLogBilling(logs); err != nil {
		return nil, err
	}
	formatUserLogs(logs, 0)
	return logs, err
}

// RecordPasswordResetDelivery is a system event, never attached to a user's
// activity feed. Only the public request ID and a fixed outcome are recorded.
func RecordPasswordResetDelivery(tenantID int64, requestID, outcome string) {
	entry := &Log{
		Type: LogTypeSystem, CreatedAt: common.GetTimestamp(), TenantID: tenantID,
		RequestId: requestID, Content: "password_reset: " + outcome, Other: "{}",
	}
	if LOG_DB == nil || createLog(entry) != nil {
		common.SysError(common.LogText("Password reset audit unavailable (request %s, outcome %s)", requestID, outcome))
	}
}

func RecordLog(userId int, logType int, content any) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   other.setContent(content),
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLogWithAdminInfo stores operator metadata under other.admin_info and
// an optional, user-visible operation descriptor under other.op for localization.
func RecordLogWithAdminInfo(userId int, logType int, content string, adminInfo *AuditAdminInfo, operation *AuditOperation, request ...*gin.Context) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   content,
	}
	if logType == LogTypeManage {
		var c *gin.Context
		if len(request) > 0 {
			c = request[0]
		}
		actorRole := 0
		if c != nil {
			actorRole = c.GetInt("role")
		}
		RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryOperation, Content: content, Other: AuditOther{AdminInfo: adminInfo, Op: operation}, Success: true})
		return
	}
	if len(request) > 0 && request[0] != nil {
		log.RequestId = request[0].GetString(common.RequestIdKey)
	}
	if adminInfo != nil || operation != nil {
		data, err := common.Marshal(AuditOther{AdminInfo: adminInfo, Op: operation})
		if err != nil {
			common.SysError(common.LogText("failed to encode log admin info: %s", err.Error()))
			return
		}
		log.Other = string(data)
	}
	if err := createLog(log); err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLoginLog writes new login events to the independent audit table.
// username 由调用方传入（登录流程已持有用户对象），避免额外的数据库查询。
// content 为英文兜底文本（用于导出）；action+params 供前端本地化渲染。
// other 包含 login_method、user_agent 等结构化信息。
func RecordLoginLog(userId, actorRole int, username string, content string, ip string, action string, params map[string]any, other AuditOther, request ...*gin.Context) {
	other.Op = &AuditOperation{Action: action, Params: params}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryLogin, Action: action, Content: content, Ip: ip, Other: other, Success: true})
}

// RecordOperationAuditLog writes new operation/security events to the audit table.
// logUserId 为日志归属者，管理审计日志应归属实际操作者；目标资源/用户放入
// action params。username 内部按 logUserId 查询。content 为英文兜底文本（供导出使用）。
// action+params 写入 Other.op，供前端本地化渲染（普通用户可见，不含敏感信息）。
// adminInfo 存放操作者身份（写入 Other.admin_info，普通用户查询时剥离）；
// auditInfo 存放路由/方法/结果等中间件兜底信息（写入 Other.audit_info，普通用户查询时剥离）。
func RecordOperationAuditLog(logUserId, actorRole int, content string, ip string, action string, params map[string]any, adminInfo *AuditAdminInfo, auditInfo *AuditRequestInfo, request ...*gin.Context) {
	username, _ := GetUsernameById(logUserId, false)
	other := AuditOther{
		Op:        &AuditOperation{Action: action, Params: params},
		AdminInfo: adminInfo,
		AuditInfo: auditInfo,
	}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	category := AuditCategoryOperation
	if adminInfo == nil {
		category = AuditCategorySecurity
	}
	status, success := 200, true
	if auditInfo != nil {
		status = auditInfo.Status
		success = auditInfo.Success
	}
	RecordAuditLog(c, AuditLog{UserId: logUserId, Username: username, ActorRole: actorRole, Category: category, Action: action, Content: content, Ip: ip, Status: status, Success: success, Other: other})
}

func RecordTopupLog(userId int, content any, callerIp string, paymentMethod string, callbackPaymentMethod string) {
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	other.MergeAdmin(map[string]any{
		"server_ip":               common.GetIp(),
		"node_name":               common.NodeName,
		"caller_ip":               callerIp,
		"payment_method":          paymentMethod,
		"callback_payment_method": callbackPaymentMethod,
		"version":                 common.Version,
	})
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      LogTypeTopup,
		Content:   other.setContent(content),
		Ip:        callerIp,
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record topup log: %s", err.Error()))
	}
}

func RecordErrorLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content any, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	recordRelayLog(c, LogTypeError, "error", userId, channelId, modelName, tokenName, other.setContent(content), tokenId, useTimeSeconds, isStream, group, other)
}

func RecordCancelledLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	recordRelayLog(c, LogTypeCancelled, "cancelled", userId, channelId, modelName, tokenName, content, tokenId, useTimeSeconds, isStream, group, other)
}

func recordRelayLog(c *gin.Context, logType int, logTypeName string, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	logger.LogInfo(c, fmt.Sprintf("record %s log: userId=%d, channelId=%d, modelName=%s, tokenName=%s, content=%s", logTypeName, userId, channelId, modelName, tokenName, common.LocalLogPreview(content)))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	otherStr := other.JSONString()
	log := &Log{
		UserId:            userId,
		Username:          username,
		CreatedAt:         common.GetTimestamp(),
		Type:              logType,
		Content:           content,
		PromptTokens:      0,
		CompletionTokens:  0,
		TokenName:         tokenName,
		ModelName:         modelName,
		Quota:             0,
		ChannelId:         channelId,
		TokenId:           tokenId,
		UseTime:           useTimeSeconds,
		IsStream:          isStream,
		Group:             group,
		Ip:                c.ClientIP(),
		RequestId:         requestId,
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	err := createLog(log)
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
}

type RecordConsumeLogParams struct {
	ChannelId        int       `json:"channel_id"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	ModelName        string    `json:"model_name"`
	TokenName        string    `json:"token_name"`
	Quota            int       `json:"quota"`
	Content          any       `json:"content"`
	TokenId          int       `json:"token_id"`
	UseTimeSeconds   int       `json:"use_time_seconds"`
	IsStream         bool      `json:"is_stream"`
	Group            string    `json:"group"`
	Other            *LogOther `json:"other"`
	SkipQuotaData    bool      `json:"-"` // Keep diagnostic logs out of dashboard usage aggregates.
}

func RecordConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams) {
	// Request plugin report hooks read what the request settled, whether or
	// not consume logs are kept.
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	if !common.LogConsumeEnabled {
		return
	}
	logger.LogInfo(c, common.LogText("record consume log: userId=%d, params=%s", userId, common.GetJsonString(params)))
	snapshot := NewConsumeLogSnapshot(c, params)
	log := snapshot.Entry(userId, c.GetString(common.RequestIdKey))
	err := createLog(log)
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
	snapshot.Export(userId)
}

// ConsumeLogSnapshot keeps only the data needed to finish accounting without
// retaining a live HTTP context across a retry.
type ConsumeLogSnapshot struct {
	Params                                          RecordConsumeLogParams
	Username, ClientIP, UpstreamRequestID, NodeName string
	CreatedAt                                       int64
	CacheReadTokens, CacheCreationTokens            int64
}

func NewConsumeLogSnapshot(c *gin.Context, params RecordConsumeLogParams) *ConsumeLogSnapshot {
	snapshot := &ConsumeLogSnapshot{
		Params: params, Username: c.GetString("username"), ClientIP: c.ClientIP(),
		UpstreamRequestID: c.GetString(common.UpstreamRequestIdKey),
		CreatedAt:         common.GetTimestamp(), NodeName: common.NodeName,
	}
	// Capture typed counters before LogOther crosses a JSON outbox boundary.
	// The creation total already includes the 5m/1h breakdown.
	if params.Other != nil {
		read, _ := params.Other.public["cache_tokens"].(int)
		creation, _ := params.Other.public["cache_creation_tokens"].(int)
		snapshot.CacheReadTokens, snapshot.CacheCreationTokens = int64(read), int64(creation)
	}
	return snapshot
}

func (s *ConsumeLogSnapshot) Entry(userId int, requestID string) *Log {
	params := s.Params
	other := params.Other
	if other == nil {
		other = NewLogOther()
	}
	content := other.setContent(params.Content)
	otherStr := other.JSONString()
	return &Log{
		UserId:            userId,
		Username:          s.Username,
		CreatedAt:         s.CreatedAt,
		Type:              LogTypeConsume,
		Content:           content,
		PromptTokens:      params.PromptTokens,
		CompletionTokens:  params.CompletionTokens,
		TokenName:         params.TokenName,
		ModelName:         params.ModelName,
		Quota:             params.Quota,
		ChannelId:         params.ChannelId,
		TokenId:           params.TokenId,
		UseTime:           params.UseTimeSeconds,
		IsStream:          params.IsStream,
		Group:             params.Group,
		Ip:                s.ClientIP,
		RequestId:         requestID,
		UpstreamRequestId: s.UpstreamRequestID,
		Other:             otherStr,
	}
}

func (s *ConsumeLogSnapshot) Export(userId int) {
	params := s.Params
	if common.DataExportEnabled && !params.SkipQuotaData {
		LogQuotaData(QuotaDataLogParams{
			UserID:              userId,
			Username:            s.Username,
			ModelName:           params.ModelName,
			Quota:               params.Quota,
			CreatedAt:           s.CreatedAt,
			TokenUsed:           params.PromptTokens + params.CompletionTokens,
			CacheReadTokens:     s.CacheReadTokens,
			CacheCreationTokens: s.CacheCreationTokens,
			UseGroup:            params.Group,
			TokenID:             params.TokenId,
			ChannelID:           params.ChannelId,
			NodeName:            s.NodeName,
		})
	}
}

type RecordTaskBillingLogParams struct {
	UserId    int
	LogType   int
	Content   any
	ChannelId int
	ModelName string
	Quota     int
	TokenId   int
	Group     string
	Other     *LogOther
	NodeName  string // 任务发起节点；为空时回退当前节点
}

func RecordTaskBillingLog(params RecordTaskBillingLogParams) {
	if params.LogType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(params.UserId, false)
	tokenName := ""
	if params.TokenId > 0 {
		if token, err := GetTokenById(params.TokenId); err == nil {
			tokenName = token.Name
		}
	}
	createdAt := common.GetTimestamp()
	other := params.Other
	if other == nil {
		other = NewLogOther()
	}
	log := &Log{
		UserId:    params.UserId,
		Username:  username,
		CreatedAt: createdAt,
		Type:      params.LogType,
		Content:   other.setContent(params.Content),
		TokenName: tokenName,
		ModelName: params.ModelName,
		Quota:     params.Quota,
		ChannelId: params.ChannelId,
		TokenId:   params.TokenId,
		Group:     params.Group,
		Other:     other.JSONString(),
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record task billing log: %s", err.Error()))
	}
	if params.LogType == LogTypeConsume && common.DataExportEnabled {
		nodeName := params.NodeName
		if nodeName == "" {
			nodeName = common.NodeName
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:    params.UserId,
			Username:  username,
			ModelName: params.ModelName,
			Quota:     params.Quota,
			CreatedAt: createdAt,
			UseGroup:  params.Group,
			TokenID:   params.TokenId,
			ChannelID: params.ChannelId,
			NodeName:  nodeName,
		})
	}
}

type LogFilter struct {
	BillingSource     string
	Type              int
	StartTimestamp    int64
	EndTimestamp      int64
	ModelName         string
	Username          string
	TokenName         string
	Channel           int
	Group             string
	RequestId         string
	UpstreamRequestId string
}

func (f LogFilter) apply(tx *gorm.DB) (*gorm.DB, error) {
	var err error
	if f.Type != LogTypeUnknown {
		tx = tx.Where("logs.type = ?", f.Type)
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", f.ModelName); err != nil {
		return nil, err
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.username", f.Username); err != nil {
		return nil, err
	}
	if f.TokenName != "" {
		tx = tx.Where("logs.token_name = ?", f.TokenName)
	}
	if f.RequestId != "" {
		tx = tx.Where("logs.request_id = ?", f.RequestId)
	}
	if f.UpstreamRequestId != "" {
		tx = tx.Where("logs.upstream_request_id = ?", f.UpstreamRequestId)
	}
	if f.StartTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", f.StartTimestamp)
	}
	if f.EndTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", f.EndTimestamp)
	}
	if f.Channel != 0 {
		tx = tx.Where("logs.channel_id = ?", f.Channel)
	}
	if f.Group != "" {
		tx = tx.Where("logs."+logGroupCol+" = ?", f.Group)
	}
	return applyLogBillingSourceFilter(tx, f.BillingSource)
}

func GetAllLogs(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, startIdx int, num int, channel int, group string, requestId string, upstreamRequestId string, billingSources ...string) (logs []*Log, total int64, err error) {
	var tx *gorm.DB
	if logType == LogTypeUnknown {
		tx = LOG_DB
	} else {
		tx = LOG_DB.Where("logs.type = ?", logType)
	}
	if len(billingSources) > 0 {
		if tx, err = applyLogBillingSourceFilter(tx, billingSources[0]); err != nil {
			return nil, 0, err
		}
	}

	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", modelName); err != nil {
		return nil, 0, err
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.username", username); err != nil {
		return nil, 0, err
	}
	if tokenName != "" {
		tx = tx.Where("logs.token_name = ?", tokenName)
	}
	if requestId != "" {
		tx = tx.Where("logs.request_id = ?", requestId)
	}
	if upstreamRequestId != "" {
		tx = tx.Where("logs.upstream_request_id = ?", upstreamRequestId)
	}
	if startTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", endTimestamp)
	}
	if channel != 0 {
		tx = tx.Where("logs.channel_id = ?", channel)
	}
	if group != "" {
		tx = tx.Where("logs."+logGroupCol+" = ?", group)
	}
	err = tx.Model(&Log{}).Count(&total).Error
	if err != nil {
		return nil, 0, err
	}
	order := "logs.created_at desc, logs.id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	err = tx.Order(order).Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		return nil, 0, err
	}
	if err = projectLogBilling(logs); err != nil {
		return nil, 0, err
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		assignDisplayLogIds(logs, startIdx)
	}

	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}

	if channelIds.Len() > 0 {
		var channels []struct {
			Id   int    `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if common.MemoryCacheEnabled {
			// Cache get channel
			for _, channelId := range channelIds.Items() {
				if cacheChannel, err := CacheGetChannel(channelId); err == nil {
					channels = append(channels, struct {
						Id   int    `gorm:"column:id"`
						Name string `gorm:"column:name"`
					}{
						Id:   channelId,
						Name: cacheChannel.Name,
					})
				}
			}
		} else {
			// Bulk query channels from DB
			if err = DB.Table("channels").Select("id, name").Where("id IN ?", channelIds.Items()).Find(&channels).Error; err != nil {
				return logs, total, err
			}
		}
		channelMap := make(map[int]string, len(channels))
		for _, channel := range channels {
			channelMap[channel.Id] = channel.Name
		}
		for i := range logs {
			logs[i].ChannelName = channelMap[logs[i].ChannelId]
		}
	}

	return logs, total, err
}

const logSearchCountLimit = 10000

func GetUserLogs(userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, startIdx int, num int, group string, requestId string, upstreamRequestId string, billingSources ...string) (logs []*Log, total int64, err error) {
	var tx *gorm.DB
	if logType == LogTypeUnknown {
		tx = LOG_DB.Where("logs.user_id = ?", userId)
	} else {
		tx = LOG_DB.Where("logs.user_id = ? and logs.type = ?", userId, logType)
	}
	if len(billingSources) > 0 {
		if tx, err = applyLogBillingSourceFilter(tx, billingSources[0]); err != nil {
			return nil, 0, err
		}
	}

	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", modelName); err != nil {
		return nil, 0, err
	}
	if tokenName != "" {
		tx = tx.Where("logs.token_name = ?", tokenName)
	}
	if requestId != "" {
		tx = tx.Where("logs.request_id = ?", requestId)
	}
	if upstreamRequestId != "" {
		tx = tx.Where("logs.upstream_request_id = ?", upstreamRequestId)
	}
	if startTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", endTimestamp)
	}
	if group != "" {
		tx = tx.Where("logs."+logGroupCol+" = ?", group)
	}
	err = tx.Model(&Log{}).Limit(logSearchCountLimit).Count(&total).Error
	if err != nil {
		common.SysError("failed to count user logs: " + err.Error())
		return nil, 0, errors.New("查询日志失败")
	}
	order := "logs.id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	err = tx.Order(order).Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		common.SysError("failed to search user logs: " + err.Error())
		return nil, 0, errors.New("查询日志失败")
	}

	if err = projectLogBilling(logs); err != nil {
		return nil, 0, err
	}
	formatUserLogs(logs, startIdx)
	return logs, total, err
}

// StreamAllLogs calls fn with each log matching filter, newest first, as an
// administrator with role sees it. Bounded cursor batches allow tenant ledger
// projections without keeping a log database connection open.
func StreamAllLogs(ctx context.Context, filter LogFilter, role int, fn func(*Log) error) error {
	tx, err := filter.apply(LOG_DB.WithContext(ctx))
	if err != nil {
		return err
	}
	visibility := logOtherVisibilityAdmin
	if role >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	}
	channelNames := make(map[int]string)
	return streamLogs(tx, "logs.created_at desc, logs.id desc", func(log *Log) error {
		if log.ChannelId != 0 {
			name, ok := channelNames[log.ChannelId]
			if !ok {
				if channel, err := CacheGetChannel(log.ChannelId); err == nil {
					name = channel.Name
				}
				channelNames[log.ChannelId] = name
			}
			log.ChannelName = name
		}
		log.formatForViewer(visibility, false)
		return fn(log)
	})
}

// StreamUserLogs is StreamAllLogs for one user's own logs, shaped like the
// user log list.
func StreamUserLogs(ctx context.Context, userId int, filter LogFilter, fn func(*Log) error) error {
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Where("logs.user_id = ?", userId))
	if err != nil {
		return err
	}
	count := 0
	return streamLogs(tx, "logs.id desc", func(log *Log) error {
		formatUserLogs([]*Log{log}, count)
		count++
		return fn(log)
	})
}

func streamLogs(tx *gorm.DB, order string, fn func(*Log) error) error {
	const batchSize = 500
	clickHouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	byTime := strings.Contains(order, "created_at") || clickHouse
	if clickHouse {
		order = clickHouseLogOrder("logs.")
	}
	var lastTime int64
	var lastID int
	var lastRequest string
	first := true
	for {
		query := tx.Session(&gorm.Session{}).Model(&Log{}).Order(order).Limit(batchSize)
		if !first {
			switch {
			case clickHouse:
				query = query.Where("logs.created_at < ? OR (logs.created_at = ? AND logs.request_id < ?)", lastTime, lastTime, lastRequest)
			case byTime:
				query = query.Where("logs.created_at < ? OR (logs.created_at = ? AND logs.id < ?)", lastTime, lastTime, lastID)
			default:
				query = query.Where("logs.id < ?", lastID)
			}
		}
		var batch []*Log
		if err := query.Find(&batch).Error; err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		// Save the stored cursor before user formatting rewrites display IDs.
		last := batch[len(batch)-1]
		lastTime, lastID, lastRequest = last.CreatedAt, last.Id, last.RequestId
		first = false
		// The query has released its connection before consulting the main ledger,
		// including when LOG_DB and DB share a single-connection pool.
		if err := projectLogBilling(batch); err != nil {
			return err
		}
		for _, entry := range batch {
			if err := fn(entry); err != nil {
				return err
			}
		}
		if len(batch) < batchSize {
			return nil
		}
	}
}

type Stat struct {
	Quota             int `json:"quota"`
	TaskRefundedQuota int `json:"task_refunded_quota"`
	Rpm               int `json:"rpm"`
	Tpm               int `json:"tpm"`
}

func SumUsedQuota(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string, userIDs ...int) (stat Stat, err error) {
	return SumUsedQuotaBySource(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group, "", userIDs...)
}

func SumUsedQuotaBySource(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string, billingSource string, userIDs ...int) (stat Stat, err error) {
	quotaExpr, err := creditEpochQuotaExpression(LOG_DB, "logs")
	if err != nil {
		return stat, err
	}
	tx := LOG_DB.Table("logs")

	// 为rpm和tpm创建单独的查询
	rpmTpmQuery := LOG_DB.Table("logs").Select("count(*) rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) tpm")
	if tx, err = applyLogBillingSourceFilter(tx, billingSource); err != nil {
		return stat, err
	}
	if rpmTpmQuery, err = applyLogBillingSourceFilter(rpmTpmQuery, billingSource); err != nil {
		return stat, err
	}

	if tx, err = applyExplicitLogTextFilter(tx, "username", username); err != nil {
		return stat, err
	}
	if rpmTpmQuery, err = applyExplicitLogTextFilter(rpmTpmQuery, "username", username); err != nil {
		return stat, err
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
		rpmTpmQuery = rpmTpmQuery.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if tx, err = applyExplicitLogTextFilter(tx, "model_name", modelName); err != nil {
		return stat, err
	}
	if rpmTpmQuery, err = applyExplicitLogTextFilter(rpmTpmQuery, "model_name", modelName); err != nil {
		return stat, err
	}
	if channel != 0 {
		tx = tx.Where("channel_id = ?", channel)
		rpmTpmQuery = rpmTpmQuery.Where("channel_id = ?", channel)
	}
	if group != "" {
		tx = tx.Where(logGroupCol+" = ?", group)
		rpmTpmQuery = rpmTpmQuery.Where(logGroupCol+" = ?", group)
	}
	if len(userIDs) > 0 {
		if userIDs[0] <= 0 {
			return stat, errors.New("invalid user scope")
		}
		tx = tx.Where("user_id = ?", userIDs[0])
		rpmTpmQuery = rpmTpmQuery.Where("user_id = ?", userIDs[0])
	}

	tx = tx.Where("type = ?", LogTypeConsume)
	rpmTpmQuery = rpmTpmQuery.Where("type = ?", LogTypeConsume)

	// 只统计最近60秒的rpm和tpm
	rpmTpmQuery = rpmTpmQuery.Where("created_at >= ?", time.Now().Add(-60*time.Second).Unix())

	// Match confirmed refunds against the original charge in the selected
	// period, even when the refund event falls outside the filters or was purged.
	taskCharge := "logs.tenant_id = 0 AND logs.quota > 0 AND logs.request_id LIKE 'task!_%' ESCAPE '!'"
	taskColumns := "id, created_at, tenant_id, user_id, type, quota, request_id"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// Standalone ClickHouse schemas may predate tenant snapshots.
		taskCharge = "logs.quota > 0 AND startsWith(logs.request_id, 'task_')"
		taskColumns = "COLUMNS('^(id|created_at|tenant_id|user_id|type|quota|request_id)$')"
	}
	// Use disjoint scopes so each candidate's gross and refunded amounts come
	// from the same read while log rows are still arriving.
	var charges struct {
		OtherQuota int
		HasTasks   int
	}
	aggregate := "COALESCE(SUM(CASE WHEN " + taskCharge + " THEN 0 ELSE " + quotaExpr + " END), 0) AS other_quota, " +
		"COALESCE(MAX(CASE WHEN " + taskCharge + " THEN 1 ELSE 0 END), 0) AS has_tasks"
	if err := tx.Session(&gorm.Session{}).Select(aggregate).Scan(&charges).Error; err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Quota = charges.OtherQuota
	if charges.HasTasks != 0 {
		taskCharges := tx.Session(&gorm.Session{}).Where(taskCharge).Select(taskColumns)
		if err := streamLogs(taskCharges, "logs.created_at desc, logs.id desc", func(entry *Log) error {
			stat.Quota += entry.Quota
			stat.TaskRefundedQuota += entry.TaskRefundedQuota
			return nil
		}); err != nil {
			common.SysError(common.LogText("failed to query log task refunds: %s", err.Error()))
			return stat, common.NewMessage("Failed to query statistics")
		}
	}
	var rateStat struct {
		Rpm int
		Tpm int
	}
	if err := rpmTpmQuery.Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, nil
}

func SumUsedToken(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int) {
	tx := LOG_DB.Table("logs").Select("COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0)")
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}
	tx.Where("type = ?", LogTypeConsume).Scan(&token)
	return token
}

func CountOldLog(ctx context.Context, targetTimestamp int64) (int64, error) {
	var total int64
	if err := LOG_DB.WithContext(ctx).Model(&Log{}).Where("created_at < ?", targetTimestamp).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func DeleteOldLogBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	if nil != ctx.Err() {
		return 0, ctx.Err()
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// ClickHouse DELETE is a heavy mutation that rewrites data parts, so
		// per-batch mutations would be pathologically slow. Remove all matching
		// rows in a single synchronous mutation regardless of limit; the reported
		// count lets the caller's progress loop complete in one pass.
		total, err := CountOldLog(ctx, targetTimestamp)
		if err != nil {
			return 0, err
		}
		if total == 0 {
			return 0, nil
		}
		if err := LOG_DB.WithContext(ctx).Exec(
			"ALTER TABLE logs DELETE WHERE created_at < ? SETTINGS mutations_sync = 1",
			targetTimestamp,
		).Error; err != nil {
			return 0, err
		}
		return total, nil
	}

	result := LOG_DB.WithContext(ctx).Where("created_at < ?", targetTimestamp).Limit(limit).Delete(&Log{})
	if nil != result.Error {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

func DeleteOldLog(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	var total int64
	for {
		count, err := DeleteOldLogBatch(ctx, targetTimestamp, limit)
		if err != nil {
			return total, err
		}
		total += count
		if count < int64(limit) {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

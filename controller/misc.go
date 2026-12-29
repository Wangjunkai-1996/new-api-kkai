package controller

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"

	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/image_studio_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/setting/video_studio_setting"
	"golang.org/x/sync/semaphore"

	"github.com/gin-gonic/gin"
)

func TestStatus(c *gin.Context) {
	err := model.PingDB()
	if err != nil {
		writeAccountStatusError(c, http.StatusServiceUnavailable, "Database connection failed")
		return
	}
	// 获取HTTP统计信息
	httpStats := middleware.GetStats()
	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"message":    "Server is running",
		"http_stats": httpStats,
	})
	return
}

func GetStatus(c *gin.Context) {

	refundAvailable := model.DB != nil && (model.WalletRefundTrackingEnabled() || os.Getenv("WALLET_REFUND_INVITATIONS_URL") != "") && model.DB.Migrator().HasTable(&model.WalletRefundCase{})
	refundNewEnabled := refundAvailable && service.WalletRefundNewEnabled(c.Request.Context())
	cs := console_setting.GetConsoleSetting()
	passkeySetting := system_setting.PasskeySettingsSnapshot()
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()

	creditEpoch := common.CreditEpochLegacy
	cutover, err := common.ParseCreditEpochCutover(common.OptionMap[common.CreditEpochOption])
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Credit currency configuration is unavailable"})
		return
	}
	if cutover != nil {
		creditEpoch = cutover.TargetEpoch + ":" + cutover.MigrationID
	}

	legalSetting := system_setting.GetLegalSettings()
	videoStudioSetting := video_studio_setting.Get()
	imageStudioSetting := image_studio_setting.Get()
	frontendMode := strings.TrimSpace(os.Getenv("FRONTEND_MODE"))
	if frontendMode == "" {
		frontendMode = "embedded"
	}

	scope, resolved := middleware.GetTenantScope(c)
	data := gin.H{
		"quality_available":           resolved && scope.TenantID == 0 && model.QualityReady(),
		"console_contract":            common.ConsoleContract(),
		"credit_epoch":                creditEpoch,
		"version":                     common.Version,
		"frontend_mode":               frontendMode,
		"wallet_refund_available":     refundAvailable,
		"wallet_refund_new_enabled":   refundNewEnabled,
		"start_time":                  common.StartTime,
		"email_verification":          common.EmailVerificationEnabled,
		"github_oauth":                common.GitHubOAuthEnabled,
		"github_client_id":            common.GitHubClientId,
		"discord_oauth":               system_setting.GetDiscordSettings().Enabled,
		"discord_client_id":           system_setting.GetDiscordSettings().ClientId,
		"linuxdo_oauth":               common.LinuxDOOAuthEnabled,
		"linuxdo_client_id":           common.LinuxDOClientId,
		"linuxdo_minimum_trust_level": common.LinuxDOMinimumTrustLevel,
		"telegram_oauth":              common.TelegramOAuthEnabled,
		"telegram_oauth_configured":   oauth.TelegramConfigurationError() == nil,
		"telegram_bot_name":           common.TelegramBotName,
		"theme":                       system_setting.GetThemeSettings().Frontend,
		"system_name":                 common.SystemName,
		"logo":                        common.Logo,
		"footer_html":                 common.Footer,
		"wechat_qrcode":               common.WeChatAccountQRCodeImageURL,
		"wechat_login":                common.WeChatAuthEnabled,
		"server_address":              system_setting.ServerAddress,
		"turnstile_check":             common.TurnstileCheckEnabled,
		"turnstile_site_key":          common.TurnstileSiteKey,
		"docs_link":                   operation_setting.GetGeneralSetting().DocsLink,
		"quota_per_unit":              common.QuotaPerUnit,
		// 兼容旧前端：保留 display_in_currency，同时提供新的 quota_display_type
		"display_in_currency":               operation_setting.IsCurrencyDisplay(),
		"quota_display_type":                operation_setting.GetQuotaDisplayType(),
		"custom_currency_symbol":            operation_setting.GetGeneralSetting().CustomCurrencySymbol,
		"custom_currency_exchange_rate":     operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate,
		"enable_batch_update":               common.BatchUpdateEnabled,
		"enable_drawing":                    common.DrawingEnabled,
		"enable_task":                       common.TaskEnabled,
		"enable_data_export":                common.DataExportEnabled,
		"data_export_default_time":          common.DataExportDefaultTime,
		"default_collapse_sidebar":          common.DefaultCollapseSidebar,
		"mj_notify_enabled":                 setting.MjNotifyEnabled,
		"chats":                             setting.Chats,
		"demo_site_enabled":                 operation_setting.DemoSiteEnabled,
		"self_use_mode_enabled":             operation_setting.SelfUseModeEnabled,
		"register_enabled":                  common.RegisterEnabled,
		"password_login_enabled":            common.PasswordLoginEnabled,
		"password_login_encryption_enabled": common.PasswordLoginEncryptionEnabled,
		"password_register_enabled":         common.PasswordRegisterEnabled,
		"default_use_auto_group":            setting.DefaultUseAutoGroup,

		"usd_exchange_rate": operation_setting.USDExchangeRate,
		"price":             operation_setting.Price,
		"stripe_unit_price": setting.StripeUnitPrice,

		// 面板启用开关
		"api_info_enabled":      cs.ApiInfoEnabled,
		"uptime_kuma_enabled":   cs.UptimeKumaEnabled,
		"announcements_enabled": cs.AnnouncementsEnabled,
		"faq_enabled":           cs.FAQEnabled,

		// 模块管理配置
		"HeaderNavModules":    common.OptionMap["HeaderNavModules"],
		"SidebarModulesAdmin": common.OptionMap["SidebarModulesAdmin"],

		"oidc_enabled":                system_setting.GetOIDCSettings().Enabled,
		"oidc_display_name":           system_setting.GetOIDCSettings().GetEffectiveDisplayName(),
		"oidc_client_id":              system_setting.GetOIDCSettings().ClientId,
		"oidc_authorization_endpoint": system_setting.GetOIDCSettings().AuthorizationEndpoint,
		"passkey_login":               passkeySetting.Enabled,
		"passkey_display_name":        passkeySetting.RPDisplayName,
		"passkey_rp_id":               passkeySetting.EffectiveRPID(),
		"passkey_rp_ids":              passkeySetting.RelyingPartyIDs(),
		"passkey_allow_insecure":      passkeySetting.AllowInsecureOrigin,
		"passkey_user_verification":   passkeySetting.UserVerification,
		"passkey_attachment":          passkeySetting.AttachmentPreference,
		"setup":                       constant.Setup,
		"user_agreement_enabled":      legalSetting.UserAgreement != "",
		"privacy_policy_enabled":      legalSetting.PrivacyPolicy != "",
		"checkin_enabled":             operation_setting.GetCheckinSetting().Enabled,
		"log_export_enabled":          operation_setting.GetLogSetting().UserExportEnabled,
		"log_max_range_days":          operation_setting.GetLogSetting().MaxRangeDays,
		"quota_remind_enabled":        common.QuotaRemindEnabled,
		"quota_remind_threshold":      common.QuotaRemindThreshold,
		"VideoStudioAccessMode":       videoStudioSetting.AccessMode,
		"ImageStudioAccessMode":       imageStudioSetting.AccessMode,
		"video_studio": gin.H{
			"access_mode":          videoStudioSetting.AccessMode,
			"multimodal_enabled":   videoStudioSetting.MultimodalEnabled,
			"processing_available": videoStudioSetting.WorkerEnabled,
			"upload_limits":        videoStudioSetting.UploadLimits(),
		},
	}

	// 根据启用状态注入可选内容
	if cs.ApiInfoEnabled {
		data["api_info"] = console_setting.GetApiInfo()
	}
	if cs.AnnouncementsEnabled {
		data["announcements"] = console_setting.GetAnnouncements()
	}
	if cs.FAQEnabled {
		data["faq"] = console_setting.GetFAQ()
	}

	// Add enabled custom OAuth providers
	customProviders := oauth.GetEnabledCustomProviders()
	if len(customProviders) > 0 {
		type CustomOAuthInfo struct {
			Id                    int    `json:"id"`
			Name                  string `json:"name"`
			Slug                  string `json:"slug"`
			Icon                  string `json:"icon"`
			ClientId              string `json:"client_id"`
			AuthorizationEndpoint string `json:"authorization_endpoint"`
			Scopes                string `json:"scopes"`
		}
		providersInfo := make([]CustomOAuthInfo, 0, len(customProviders))
		for _, p := range customProviders {
			config := p.GetConfig()
			providersInfo = append(providersInfo, CustomOAuthInfo{
				Id:                    config.Id,
				Name:                  config.Name,
				Slug:                  config.Slug,
				Icon:                  config.Icon,
				ClientId:              config.ClientId,
				AuthorizationEndpoint: config.AuthorizationEndpoint,
				Scopes:                config.Scopes,
			})
		}
		data["custom_oauth_providers"] = providersInfo
	}
	if walletUsageOverviewEnabled(c, common.OptionMap[model.MemberWalletUsageOverviewOption]) {
		data["member_wallet_usage_overview_enabled"] = true
	}
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		config, configErr := service.ResolveTenantSiteConfig(model.DB, tenant)
		if configErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "tenant site is unavailable"})
			return
		}
		data["system_name"], data["logo"], data["server_address"] = config.SiteName, config.Logo, "https://"+tenant.Hostname
		data["tenant_id"], data["enabled_modules"] = tenant.TenantID, config.EnabledModules
		for _, key := range []string{"github_oauth", "discord_oauth", "linuxdo_oauth", "telegram_oauth", "telegram_oauth_configured", "wechat_login", "oidc_enabled", "passkey_login", "enable_drawing", "enable_task", "subscription_enabled", "redemption_enabled", "invitation_enabled", "checkin_enabled", "default_use_auto_group", "uptime_kuma_enabled", "api_info_enabled", "faq_enabled"} {
			data[key] = false
		}
		for _, key := range []string{"github_client_id", "discord_client_id", "linuxdo_client_id", "telegram_bot_name", "wechat_qrcode", "oidc_client_id", "oidc_authorization_endpoint", "passkey_rp_id", "SidebarModulesAdmin"} {
			data[key] = ""
		}
		for _, key := range []string{"api_info", "faq", "announcements", "custom_oauth_providers", "passkey_rp_ids"} {
			delete(data, key)
		}
		data["maintenance"] = config.Maintenance
		if config.Maintenance {
			data["register_enabled"], data["password_register_enabled"] = false, false
		}
		data["announcements_enabled"] = config.Announcement != ""
		data["VideoStudioAccessMode"], data["ImageStudioAccessMode"] = "disabled", "disabled"
		data["video_studio"] = gin.H{"access_mode": "disabled", "processing_available": false}
		c.Header("Cache-Control", "no-store")
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
	return
}

func GetNotice(c *gin.Context) {
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		config, err := service.ResolveTenantSiteConfig(model.DB, tenant)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		common.ApiSuccess(c, config.Announcement)
		return
	}
	common.OptionMapRWMutex.RLock()
	notice := common.OptionMap["Notice"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, notice)
}

func GetAbout(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	about := common.OptionMap["About"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, about)
}

func GetUserAgreement(c *gin.Context) {
	serveRevalidatedJSON(c, system_setting.GetLegalSettings().UserAgreement)
}

func GetPrivacyPolicy(c *gin.Context) {
	serveRevalidatedJSON(c, system_setting.GetLegalSettings().PrivacyPolicy)
}

func GetMidjourney(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Midjourney"],
	})
	return
}

func GetHomePageContent(c *gin.Context) {
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		config, err := service.ResolveTenantSiteConfig(model.DB, tenant)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		common.ApiSuccess(c, config.HomepageContent)
		return
	}
	common.OptionMapRWMutex.RLock()
	homePageContent := common.OptionMap["HomePageContent"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, homePageContent)
}

// Limit anonymous email work independently of the per-IP request limits.
const maxAccountEmails = 32

var accountEmailSlots = semaphore.NewWeighted(maxAccountEmails)

// WaitForAccountEmails drains accepted work after HTTP shutdown, before the DB closes.
func WaitForAccountEmails(ctx context.Context) error {
	if err := accountEmailSlots.Acquire(ctx, maxAccountEmails); err != nil {
		return err
	}
	accountEmailSlots.Release(maxAccountEmails)
	return nil
}

// Keep both the account lookup and provider latency out of the HTTP response.
// Never pass a pooled Gin context or the original request to the worker.
func dispatchAccountEmail(c *gin.Context, deliver func(lang, requestID string)) {
	lang, requestID := i18n.StatedLang(c), c.GetString(common.RequestIdKey)
	if !accountEmailSlots.TryAcquire(1) {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	go func() {
		defer accountEmailSlots.Release(1)
		defer func() {
			if recover() != nil {
				common.SysError(common.LogText("Account email worker panicked (request %s)", requestID))
			}
		}()
		deliver(lang, requestID)
	}()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}

func SendEmailVerification(c *gin.Context) {
	requireEmail, err := passwordRegistrationPolicy()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !requireEmail {
		common.ApiErrorT(c, "Email verification for registration is disabled")
		return
	}
	email, err := service.ValidateAccountEmail(c.Query("email"))
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	siteName, err := accountEmailSiteName(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	tenantID := model.PlatformTenantID
	if tenant, ok := middleware.GetTenantContext(c); ok {
		tenantID = tenant.TenantID
	}
	key := tenantEmailVerificationKey(c, email)
	dispatchAccountEmail(c, func(lang, requestID string) {
		if err := model.EnsureEmailAvailableForTenant(email, 0, tenantID); err != nil {
			if !errors.Is(err, model.ErrEmailAlreadyTaken) {
				common.SysError(common.LogText("Registration email lookup failed (request %s, error %T)", requestID, err))
			}
			return
		}
		if enabled, err := passwordRegistrationPolicy(); err != nil || !enabled {
			return
		}
		code := common.GenerateVerificationCode(6)
		common.RegisterVerificationCodeWithKey(key, code, common.EmailVerificationPurpose)

		systemName := map[string]any{"SystemName": html.EscapeString(siteName)}
		subject := i18n.Translate(lang, i18n.MsgEmailVerificationSubject, map[string]any{"SystemName": siteName})
		content := fmt.Sprintf("<p>%s</p>"+
			"<p>%s</p>"+
			"<p>%s</p>",
			i18n.Translate(lang, i18n.MsgEmailVerificationGreeting, systemName),
			i18n.Translate(lang, i18n.MsgEmailVerificationCode, map[string]any{"Code": code}),
			i18n.Translate(lang, i18n.MsgEmailVerificationValidity, map[string]any{"Minutes": common.VerificationValidMinutes}))
		if err := common.SendEmailWithSenderName(subject, email, content, siteName); err != nil {
			common.ConsumeCodeWithKey(key, code, common.EmailVerificationPurpose)
			common.SysError(common.LogText("Registration email delivery failed (request %s, error %T)", requestID, err))
		}
	})
}

func SendPasswordResetEmail(c *gin.Context) {
	if !requirePasswordLogin(c) {
		return
	}
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	siteName, err := accountEmailSiteName(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.OptionMapRWMutex.RLock()
	serverAddress := system_setting.ServerAddress
	common.OptionMapRWMutex.RUnlock()
	tenantID := model.PlatformTenantID
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		tenantID = tenant.TenantID
		serverAddress = "https://" + tenant.Hostname
	}
	resetKey := tenantEmailVerificationKey(c, email)
	dispatchAccountEmail(c, func(lang, requestID string) {
		outcome := "worker_failed"
		defer func() { model.RecordPasswordResetDelivery(tenantID, requestID, outcome) }()
		user, err := model.GetUniqueUserByEmailForTenant(email, tenantID)
		if err != nil {
			switch {
			case errors.Is(err, model.ErrEmailNotFound):
				outcome = "no_match"
			case errors.Is(err, model.ErrEmailAmbiguous):
				outcome = "ambiguous"
			default:
				outcome = "lookup_failed"
			}
			return
		}
		common.OptionMapRWMutex.RLock()
		enabled := common.PasswordLoginEnabled
		common.OptionMapRWMutex.RUnlock()
		if !enabled || model.NormalizeEmail(user.Email) != email {
			outcome = "ineligible"
			return
		}
		code := common.GenerateVerificationCode(0)
		if err := common.StorePasswordResetCode(resetKey, code); err != nil {
			outcome = "store_failed"
			return
		}
		link := fmt.Sprintf("%s/user/reset?email=%s&token=%s", serverAddress, url.QueryEscape(email), url.QueryEscape(code))
		if preferred := user.GetSetting().Language; preferred != "" {
			lang = preferred
		}

		systemName := map[string]any{"SystemName": html.EscapeString(siteName)}
		linkParams := map[string]any{"Link": html.EscapeString(link)}
		subject := i18n.Translate(lang, i18n.MsgEmailPasswordResetSubject, map[string]any{"SystemName": siteName})
		content := fmt.Sprintf("<p>%s</p>"+
			"<p>%s</p>"+
			"<p>%s </p>"+
			"<p>%s</p>",
			i18n.Translate(lang, i18n.MsgEmailPasswordResetGreeting, systemName),
			i18n.Translate(lang, i18n.MsgEmailPasswordResetLink, linkParams),
			i18n.Translate(lang, i18n.MsgEmailPasswordResetLinkFallback, linkParams),
			i18n.Translate(lang, i18n.MsgEmailPasswordResetValidity, map[string]any{"Minutes": common.VerificationValidMinutes}))
		outcome = common.SendPasswordResetMail(subject, strings.TrimSpace(user.Email), content, siteName)
		if outcome != common.PasswordResetMailAccepted {
			if _, err := common.ConsumePasswordResetCode(resetKey, code); err != nil {
				common.SysError(common.LogText("Password reset invalidation failed (request %s)", requestID))
			}
		}
	})
}

type PasswordResetRequest struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

func ResetPassword(c *gin.Context) {
	if !requirePasswordLogin(c) {
		return
	}
	var req PasswordResetRequest
	err := common.DecodeJson(c.Request.Body, &req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	req.Email = model.NormalizeEmail(req.Email)
	if req.Email == "" || req.Token == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	valid, err := common.ConsumePasswordResetCode(tenantEmailVerificationKey(c, req.Email), req.Token)
	if err != nil {
		common.SysError(common.LogText("Password reset store unavailable (request %s)", c.GetString(common.RequestIdKey)))
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	if !valid {
		common.ApiErrorI18n(c, i18n.MsgUserPasswordResetLinkInvalid)
		return
	}
	password := common.GenerateVerificationCode(12)
	tenantID := model.PlatformTenantID
	if tenant, ok := middleware.GetTenantContext(c); ok {
		tenantID = tenant.TenantID
	}
	err = model.ResetUserPasswordByEmailForTenant(req.Email, password, tenantID)
	if err != nil {
		if errors.Is(err, model.ErrEmailNotFound) || errors.Is(err, model.ErrEmailAmbiguous) {
			common.ApiErrorT(c, "Password reset link is invalid or has expired")
			return
		}
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    password,
	})
	return
}

func tenantEmailVerificationKey(c *gin.Context, email string) string {
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		return fmt.Sprintf("tenant:%d:%s", tenant.TenantID, model.NormalizeEmail(email))
	}
	return model.NormalizeEmail(email)
}

func accountEmailSiteName(c *gin.Context) (string, error) {
	if tenant, ok := middleware.GetTenantContext(c); ok && tenant.TenantID > model.PlatformTenantID {
		config, err := service.ResolveTenantSiteConfig(model.DB, tenant)
		if err != nil {
			return "", err
		}
		return config.SiteName, nil
	}
	return common.SystemName, nil
}

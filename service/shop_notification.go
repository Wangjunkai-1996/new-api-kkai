package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

var (
	ErrShopNotificationSkipped = errors.New("shop notification destination or subscription changed")
	shopPushPlusTokenPattern   = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,128}$`)
	shopNotificationZone       = time.FixedZone("CST", 8*3600)
	shopPushPlusLimit          common.InMemoryRateLimiter
	shopPushPlusBlocked        atomic.Pointer[[sha256.Size]byte]
	shopPushPlusClient         = &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

func SealShopPushPlusToken(token string) (model.ShopSecret, error) {
	if !shopPushPlusTokenPattern.MatchString(token) {
		return model.ShopSecret{}, model.ErrShopInvalid
	}
	return SealShopSecret(token, shopObjectBinding("pushplus_token", "settings", "1"))
}

func ValidShopNotificationEmail(address string) bool {
	if len(address) > 254 || strings.ContainsAny(address, "\r\n,;") {
		return false
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address
}

func ShopNotificationEmailConfigured() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	switch common.OptionMap["EmailProvider"] {
	case "resend":
		return common.ValidateResendConfiguration(common.OptionMap["ResendApiKey"], common.OptionMap["ResendFrom"]) == nil
	case "", "smtp":
		from := common.SMTPFrom
		if from == "" {
			from = common.SMTPAccount
		}
		return common.SMTPServer != "" && common.SMTPPort > 0 && ValidShopNotificationEmail(from)
	default:
		return false
	}
}

// Decode the same allowlisted references for delivery and for the admin history.
// The queue never contains addresses, message bodies, or buyer input.
func ParseShopAdminNotification(event model.KKAIOutboxEvent) (model.ShopAdminNotification, string, error) {
	var n model.ShopAdminNotification
	if event.Topic != model.ShopTopicAdminNotification || len(event.Payload) > 4096 ||
		common.UnmarshalStrict([]byte(event.Payload), &n) != nil || n.SchemaVersion != 1 ||
		(n.Channel != "email" && n.Channel != "pushplus") ||
		!strings.HasPrefix(event.EventKey, model.ShopAdminNotificationPrefix+n.Kind+":"+n.Channel+":") {
		return n, "", model.ErrShopInvalid
	}
	ref, ok := strings.CutPrefix(event.AggregateID, n.Channel+":")
	if !ok || !shopProofID(ref) {
		return n, "", model.ErrShopInvalid
	}
	switch n.Kind {
	case "test":
		if ref != "shop-test" || n.OrderID != 0 || n.AftersaleID != 0 {
			return n, "", model.ErrShopInvalid
		}
		return n, "", nil
	case "aftersale_created":
		if n.AftersaleID <= 0 {
			return n, "", model.ErrShopInvalid
		}
	case "manual_paid", "buyer_input_completed":
		if n.AftersaleID != 0 {
			return n, "", model.ErrShopInvalid
		}
	default:
		return n, "", model.ErrShopInvalid
	}
	if n.OrderID <= 0 {
		return n, "", model.ErrShopInvalid
	}
	return n, ref, nil
}

func (h ShopOutboxHandler) sendAdminNotification(ctx context.Context, db *gorm.DB, event model.KKAIOutboxEvent) error {
	n, orderNo, err := ParseShopAdminNotification(event)
	if err != nil {
		return PermanentKKAIOutboxError(err)
	}
	store, err := model.GetShopSettings(db)
	if err != nil {
		return err
	}
	settings, err := store.NotificationSettings()
	if err != nil {
		return PermanentKKAIOutboxError(err)
	}
	if !settings.Enabled(n.Kind, n.Channel) || !n.MatchesDestination(settings) {
		return PermanentKKAIOutboxError(ErrShopNotificationSkipped)
	}

	title, content := "KK 商城 · 通知测试", "<p>这是一条商城管理员测试通知。</p>"
	path := "/shop-admin/settings"
	if n.Kind != "test" {
		var order model.ShopOrder
		err = db.Select("snapshot_json", "amount_minor", "currency", "currency_exponent", "payment_state", "delivery_state").
			Where("id = ? AND public_id = ? AND tenant_id = ?", n.OrderID, orderNo, model.PlatformTenantID).First(&order).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return PermanentKKAIOutboxError(model.ErrShopNotFound)
		}
		if err != nil {
			return err
		}
		var snapshot model.ShopOrderSnapshot
		if common.UnmarshalJsonStr(order.SnapshotJSON, &snapshot) != nil || order.PaymentState != "paid" ||
			order.Currency != "CNY" || order.CurrencyExponent != 2 || order.AmountMinor <= 0 ||
			(n.Kind != "aftersale_created" && snapshot.DeliveryType != "manual") {
			return PermanentKKAIOutboxError(model.ErrShopInvalid)
		}
		path = "/shop-admin/orders/" + orderNo
		switch n.Kind {
		case "manual_paid":
			title = "KK 商城 · 人工订单已付款"
		case "buyer_input_completed":
			title = "KK 商城 · 买家已补齐资料"
		case "aftersale_created":
			var sale model.ShopAftersale
			err = db.Select("public_id").Where("id = ? AND order_id = ? AND tenant_id = ?", n.AftersaleID, n.OrderID, model.PlatformTenantID).First(&sale).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !shopProofID(sale.PublicID)) {
				return PermanentKKAIOutboxError(model.ErrShopNotFound)
			}
			if err != nil {
				return err
			}
			title = "KK 商城 · 新售后申请"
			path = "/shop-admin/aftersales/" + sale.PublicID
		}
		content = fmt.Sprintf("<p>%s</p><p>商品　%s<br>金额　¥%d.%02d<br>订单号　%s</p>", title, html.EscapeString(snapshot.Name), order.AmountMinor/100, order.AmountMinor%100, orderNo)
		if n.Kind == "manual_paid" && order.DeliveryState == "awaiting_input" {
			content += "<p>等待买家补充资料。</p>"
		}
	}
	content += "<p>通知时间　" + time.Unix(event.CreatedAt, 0).In(shopNotificationZone).Format("2006-01-02 15:04:05") + "（北京时间）</p>"
	base, err := url.Parse(system_setting.ServerAddress)
	if err == nil && base.Scheme == "https" && base.Hostname() != "" && base.User == nil {
		base.RawQuery, base.Fragment = "", ""
		content += `<p><a href="` + html.EscapeString(base.JoinPath(path).String()) + `">登录商城后台查看</a></p>`
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if n.Channel == "email" {
		if !ValidShopNotificationEmail(settings.Email) {
			return PermanentKKAIOutboxError(model.ErrShopInvalid)
		}
		send := h.Send
		if send == nil {
			if !ShopNotificationEmailConfigured() {
				return ErrShopChannelUnavailable
			}
			send = common.SendNotificationEmail
		}
		if send(title, settings.Email, content) != nil {
			return errors.New("shop admin email submission failed")
		}
		return nil
	}
	var token string
	if err = OpenShopSecret(settings.PushPlusToken, shopObjectBinding("pushplus_token", "settings", "1"), &token); err != nil {
		return err
	}
	// The leader defers bursts without holding the shared delivery worker or
	// spending retries. The provider enforces the account-wide quota.
	shopPushPlusLimit.Init(0)
	if !shopPushPlusLimit.Request("wechat", 5, 60) {
		return DeferKKAIOutboxUntil(time.Now().Add(time.Minute), errors.New("shop wechat rate limit"))
	}
	return sendShopPushPlus(ctx, token, title, content)
}

// PushPlus accepts a message asynchronously. Never follow redirects with the
// token or persist a provider response that might echo the submitted data.
func sendShopPushPlus(ctx context.Context, token, title, content string) error {
	// After code 900, stop calling PushPlus for this token for the rest
	// of the day. Do not retain the token or block a replacement account.
	day := time.Now().In(shopNotificationZone).Format(time.DateOnly)
	accountDay := sha256.Sum256([]byte(day + token))
	if blocked := shopPushPlusBlocked.Load(); blocked != nil && *blocked == accountDay {
		return PermanentKKAIOutboxError(errors.New("shop wechat account restricted"))
	}
	body, err := common.Marshal(map[string]string{"token": token, "title": title, "content": content, "template": "html", "channel": "wechat"})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.pushplus.plus/send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := shopPushPlusClient.Do(req)
	if err != nil {
		return errors.New("shop wechat request failed")
	}
	defer resp.Body.Close()
	var result struct {
		Code int `json:"code"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if resp.StatusCode != http.StatusOK || err != nil || len(raw) > 8192 || common.Unmarshal(raw, &result) != nil {
		return errors.New("invalid shop wechat response")
	}
	switch result.Code {
	case 200:
		return nil
	case 900:
		shopPushPlusBlocked.Store(&accountDay)
		return PermanentKKAIOutboxError(errors.New("shop wechat account restricted"))
	case 302, 401, 403, 404, 805, 888, 903, 905, 999:
		return PermanentKKAIOutboxError(fmt.Errorf("shop wechat rejected request (%d)", result.Code))
	default:
		return errors.New("shop wechat submission failed")
	}
}

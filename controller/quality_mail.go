package controller

import (
	"errors"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func QualityLaunchMail(c *gin.Context) {
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodGet {
		report, err := model.QualityMailStatus(model.DB.WithContext(ctx))
		if err != nil {
			qualityError(c, err)
			return
		}
		common.ApiSuccess(c, report)
		return
	}
	var fields map[string]common.RawMessage
	var in model.QualityMailRequest
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 2048), &fields); err != nil {
		qualityError(c, model.ErrQualityInvalid)
		return
	}
	data, err := common.Marshal(fields)
	if err != nil || common.Unmarshal(data, &in) != nil {
		qualityError(c, model.ErrQualityInvalid)
		return
	}
	allowed := map[string][]string{
		"preview":   {"action"},
		"freeze":    {"action", "digest"},
		"send":      {"action", "digest", "version", "limit"},
		"reconcile": {"action", "digest", "version", "user_id", "outcome"},
	}[in.Action]
	if len(allowed) == 0 || len(allowed) != len(fields) {
		qualityError(c, model.ErrQualityInvalid)
		return
	}
	for field := range fields {
		if !slices.Contains(allowed, field) {
			qualityError(c, model.ErrQualityInvalid)
			return
		}
	}
	report, err := model.RunQualityMail(ctx, c.GetInt("id"), in)
	if err != nil {
		qualityError(c, err)
		return
	}
	common.ApiSuccess(c, report)
}

// The token stays in the URL fragment and is only posted after confirmation.
// The public opt-out remains available while promotion or sending is paused.
func QualityUnsubscribe(c *gin.Context) {
	scope, ok := middleware.GetTenantScope(c)
	if !ok || scope.TenantID != 0 {
		c.AbortWithStatus(404)
		return
	}
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
	page := func(code int, body string) {
		c.Data(code, "text/html; charset=utf-8", []byte(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>KKAI 小站 · 产品更新</title><style>body{font:16px/1.75 system-ui;color:#172b44;background:#f3f6fa;margin:0}main{max-width:27rem;background:white;border:1px solid #dee6ef;border-radius:18px;padding:28px;margin:13vh auto}h1{font-size:24px}button{font:inherit;background:#103766;color:white;padding:9px 18px;border:0;border-radius:9px}button:disabled{opacity:.5}</style><main>KKAI 小站`+body+`</main></html>`))
	}
	if c.Request.Method == http.MethodGet {
		page(200, `<h1>退订产品更新邮件</h1><p>退订后，你仍会收到账号安全和必要的服务通知。</p><form method="post" action="/api/quality/unsubscribe"><input type="hidden" name="token"><button disabled>确认退订</button></form><noscript>请启用 JavaScript 后重新打开邮件中的链接。</noscript><script>const t=location.hash.slice(1);if(/^[a-f0-9]{64}$/.test(t)){document.querySelector('input').value=t;document.querySelector('button').disabled=false}else{document.querySelector('p').textContent='请重新打开邮件中的完整退订链接。'}</script>`)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512)
	if c.ContentType() != "application/x-www-form-urlencoded" || c.Request.ParseForm() != nil || len(c.Request.PostForm["token"]) != 1 {
		page(400, "<h1>请打开邮件中的完整退订链接</h1>")
		return
	}
	err := model.UnsubscribeQualityMail(model.DB.WithContext(c.Request.Context()), c.Request.PostForm.Get("token"))
	switch {
	case err == nil:
		page(200, "<h1>已退订产品更新邮件</h1><p>你可以关闭此页面。</p>")
	case errors.Is(err, model.ErrQualityInvalid), errors.Is(err, gorm.ErrRecordNotFound):
		page(400, "<h1>请打开邮件中的完整退订链接</h1>")
	default:
		page(503, "<h1>暂时无法退订，请稍后重试</h1>")
	}
}

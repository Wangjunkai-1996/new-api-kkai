package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func KKAIPolicyMessageForKeyword() string {
	return "提示：本次请求包含暂不支持的内容，已停止处理。请修改相关内容后重试。本次拦截仅针对当前请求，不会停用你的账号或 API Key。"
}

const cyberWarning = "安全警告：本次请求已触发安全策略，涉嫌违规或滥用，已停止处理。"
const cyberBanNotice = "请立即停止相关行为，继续违规将导致账号封禁。"

func KKAIPolicyMessageForCyber(c *gin.Context) string {
	if c == nil {
		return KKAIPolicyMessageForCyberWithoutKey()
	}
	if c.GetBool(kkaiPolicySuspendedContextKey) {
		return cyberWarning + "因多次违规，账号已暂停使用，请联系管理员进行人工复核。"
	}
	seconds := c.GetInt(kkaiPolicyCooldownContextKey)
	switch {
	case seconds > 60:
		return cyberWarning + fmt.Sprintf("当前账号下所有 API Key 已冷却，剩余 %d 秒。", seconds) + cyberBanNotice
	case seconds > 0:
		return cyberWarning + fmt.Sprintf("当前 API Key 将冷却 %d 秒。", seconds) + cyberBanNotice
	default:
		return KKAIPolicyMessageForCyberWithoutKey()
	}
}

func KKAIPolicyMessageForCyberWithoutKey() string {
	return cyberWarning + cyberBanNotice
}

func KKAIPolicyMessageForKeyCooldown(retryAfter int) string {
	if retryAfter < 1 {
		retryAfter = 1
	}
	return fmt.Sprintf("安全警告：请求仍在冷却中，请在 %d 秒后重试。", retryAfter) + cyberBanNotice
}

func KKAIPolicyMessageForKeyCooldownUnavailable() string {
	return "安全策略状态暂时不可用，本次请求未发送至模型服务。请稍后重试。"
}

func KKAIPolicyMessageForLocalCode(code types.ErrorCode) string {
	switch code {
	case types.ErrorCodeRequestPolicyBlocked:
		return "本次请求未通过安全审查，已停止处理。请修改请求内容后重试。"
	case types.ErrorCodePolicyContextIncomplete:
		return "请求上下文无法被完整审查，已停止处理。请重新提交完整上下文。"
	case types.ErrorCodePolicyAuditUnavailable:
		return "安全审查服务暂时不可用，本次请求未发送至模型服务。请稍后重试。"
	case types.ErrorCodeSessionBlockedByCyberPolicy:
		return "当前会话暂时无法继续，请新建会话后重试。"
	default:
		return "本次请求已被安全策略停止处理。"
	}
}

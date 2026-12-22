package middleware

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/common/limiter"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	ModelRequestRateLimitCountMark        = "MRRL"
	ModelRequestRateLimitSuccessCountMark = "MRRLS"
	modelRateLimitTimeFormat              = "2006-01-02T15:04:05.000Z"
)

// 检查Redis中的请求限制
func checkRedisRateLimit(ctx context.Context, rdb *redis.Client, key string, maxCount int, duration int64) (bool, error) {
	// 如果maxCount为0，表示不限制
	if maxCount == 0 {
		return true, nil
	}

	// 获取当前计数
	length, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		return false, err
	}

	// 如果未达到限制，允许请求
	if length < int64(maxCount) {
		return true, nil
	}

	// 检查时间窗口
	oldTimeStr, _ := rdb.LIndex(ctx, key, -1).Result()
	oldTime, err := time.Parse(modelRateLimitTimeFormat, oldTimeStr)
	if err != nil {
		return false, err
	}

	nowTimeStr := time.Now().UTC().Format(modelRateLimitTimeFormat)
	nowTime, err := time.Parse(modelRateLimitTimeFormat, nowTimeStr)
	if err != nil {
		return false, err
	}
	// 如果在时间窗口内已达到限制，拒绝请求
	subTime := nowTime.Sub(oldTime).Seconds()
	if int64(subTime) < duration {
		rdb.Expire(ctx, key, time.Duration(setting.ModelRequestRateLimitDurationMinutes)*time.Minute)
		return false, nil
	}

	return true, nil
}

// 记录Redis请求
func recordRedisRequest(ctx context.Context, rdb *redis.Client, key string, maxCount int) {
	// 如果maxCount为0，不记录请求
	if maxCount == 0 {
		return
	}

	now := time.Now().UTC().Format(modelRateLimitTimeFormat)
	rdb.LPush(ctx, key, now)
	rdb.LTrim(ctx, key, 0, int64(maxCount-1))
	rdb.Expire(ctx, key, time.Duration(setting.ModelRequestRateLimitDurationMinutes)*time.Minute)
}

// Redis限流处理器
func redisRateLimitHandler(subject string, duration int64, totalMaxCount, successMaxCount int) gin.HandlerFunc {
	return withModelLimit(func(c *gin.Context) (func(bool), int, string) {
		return reserveRedisModelLimit(c, subject, duration, totalMaxCount, successMaxCount)
	})
}

func reserveRedisModelLimit(c *gin.Context, subject string, duration int64, totalMaxCount, successMaxCount int) (func(bool), int, string) {
	ctx := context.Background()
	rdb := common.RDB

	// 1. 检查成功请求数限制
	successKey := tenantRateLimitKey(c, fmt.Sprintf("rateLimit:%s:%s", ModelRequestRateLimitSuccessCountMark, subject))
	allowed, err := checkRedisRateLimit(ctx, rdb, successKey, successMaxCount, duration)
	if err != nil {
		fmt.Println(common.LogText("failed to check the successful request limit: %s", err.Error()))
		return nil, http.StatusInternalServerError, "rate_limit_check_failed"
	}
	if !allowed {
		return nil, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitReached, map[string]any{"Minutes": setting.ModelRequestRateLimitDurationMinutes, "Max": successMaxCount})
	}

	//2.检查总请求数限制并记录总请求（当totalMaxCount为0时会自动跳过，使用令牌桶限流器
	if totalMaxCount > 0 {
		totalKey := tenantRateLimitKey(c, fmt.Sprintf("rateLimit:%s", subject))
		// 初始化
		tb := limiter.New(ctx, rdb)
		allowed, err = tb.Allow(
			ctx,
			totalKey,
			limiter.WithCapacity(rateLimitCapacity(totalMaxCount, duration)),
			limiter.WithRate(int64(totalMaxCount)),
			limiter.WithRequested(duration),
		)

		if err != nil {
			fmt.Println(common.LogText("failed to check the total request limit: %s", err.Error()))
			return nil, http.StatusInternalServerError, "rate_limit_check_failed"
		}

		if !allowed {
			return nil, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitTotalReached, map[string]any{"Minutes": setting.ModelRequestRateLimitDurationMinutes, "Max": totalMaxCount})
		}
	}

	return func(success bool) {
		if success {
			recordRedisRequest(ctx, rdb, successKey, successMaxCount)
		}
	}, 0, ""
}

// 内存限流处理器
func memoryRateLimitHandler(subject string, duration int64, totalMaxCount, successMaxCount int) gin.HandlerFunc {
	inMemoryRateLimiter.Init(time.Duration(setting.ModelRequestRateLimitDurationMinutes) * time.Minute)

	return withModelLimit(func(c *gin.Context) (func(bool), int, string) {
		return reserveMemoryModelLimit(c, subject, duration, totalMaxCount, successMaxCount)
	})
}

func reserveMemoryModelLimit(c *gin.Context, subject string, duration int64, totalMaxCount, successMaxCount int) (func(bool), int, string) {
	totalKey := tenantRateLimitKey(c, ModelRequestRateLimitCountMark+subject)
	successKey := tenantRateLimitKey(c, ModelRequestRateLimitSuccessCountMark+subject)

	// 1. 检查总请求数限制（当totalMaxCount为0时跳过）
	if totalMaxCount > 0 && !inMemoryRateLimiter.Request(totalKey, totalMaxCount, duration) {
		return nil, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitTotalReached, map[string]any{"Minutes": setting.ModelRequestRateLimitDurationMinutes, "Max": totalMaxCount})
	}

	var reservation *common.RateLimitReservation
	if successMaxCount > 0 {
		reservation = inMemoryRateLimiter.Reserve(successKey, successMaxCount, duration)
		if reservation == nil {
			return nil, http.StatusTooManyRequests, i18n.T(c, i18n.MsgRateLimitReached, map[string]any{"Minutes": setting.ModelRequestRateLimitDurationMinutes, "Max": successMaxCount})
		}
	}
	return reservation.Complete, 0, ""
}

// A reservation belongs to one logical request, even when it tries several channels.
func withModelLimit(acquire func(*gin.Context) (func(bool), int, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		finish, status, message := acquire(c)
		if status != 0 {
			abortWithOpenAiMessage(c, status, message)
			return
		}
		success := false
		defer func() { finish(success) }()
		c.Next()
		success = modelRequestSucceeded(c)
	}
}

const customGroupRateChecks = "custom_group_rate_checks"

// ApplyCustomGroupLimit runs after distribution and before an upstream attempt.
// The outer middleware finalizes successful counts only for the serving group.
func ApplyCustomGroupLimit(c *gin.Context, group string) *types.NewAPIError {
	raw, _ := c.Get(customGroupRateChecks)
	checks, _ := raw.(map[string]func(bool))
	if checks == nil || checks[group] != nil {
		return nil
	}
	total, success, found := setting.GetGroupRateLimit(group)
	if !found {
		return nil
	}
	subject := strconv.Itoa(c.GetInt("id")) + ":" + group
	duration := rateLimitDurationSeconds(setting.ModelRequestRateLimitDurationMinutes)
	acquire := reserveMemoryModelLimit
	if common.RedisEnabled {
		acquire = reserveRedisModelLimit
	}
	finish, status, message := acquire(c, subject, duration, total, success)
	if status != 0 {
		return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeInvalidRequest, status, types.ErrOptionWithSkipRetry())
	}
	checks[group] = finish
	return nil
}

func modelRequestSucceeded(c *gin.Context) bool {
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	return c.Writer.Status() < 400 && !status.ResponseFailed()
}

func resolveModelRequestRateLimit(c *gin.Context) (totalMaxCount, successMaxCount int) {
	group := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	return ModelRateLimitForGroup(c, group)
}

// ModelRateLimitForGroup resolves the same account and group policy for relay and pricing.
func ModelRateLimitForGroup(c *gin.Context, group string) (totalMaxCount, successMaxCount int) {
	totalMaxCount = setting.ModelRequestRateLimitCount
	successMaxCount = setting.ModelRequestRateLimitSuccessCount
	if groupTotalCount, groupSuccessCount, found := setting.GetGroupRateLimit(group); found {
		totalMaxCount = groupTotalCount
		successMaxCount = groupSuccessCount
	}

	username := common.GetContextKeyString(c, constant.ContextKeyUserName)
	if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > 0 {
		username = ""
	} // Tenant usernames are not platform identities.
	if userTotalCount, userSuccessCount, found := setting.GetUserRateLimit(c.GetInt("id"), username); found {
		totalMaxCount = userTotalCount
		successMaxCount = userSuccessCount
	}
	return totalMaxCount, successMaxCount
}

// ModelRequestRateLimit 模型请求限流中间件
func ModelRequestRateLimit() func(c *gin.Context) {
	return func(c *gin.Context) {
		// 在每个请求时检查是否启用限流
		if !setting.ModelRequestRateLimitEnabled {
			c.Next()
			return
		}

		// 计算限流参数
		duration := rateLimitDurationSeconds(setting.ModelRequestRateLimitDurationMinutes)
		totalMaxCount, successMaxCount := resolveModelRequestRateLimit(c)
		subject := strconv.Itoa(c.GetInt("id"))
		group := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		if group == "" {
			group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		}
		username := common.GetContextKeyString(c, constant.ContextKeyUserName)
		if common.GetContextKeyInt64(c, constant.ContextKeyTenantID) > 0 {
			username = ""
		}
		_, _, userOverride := setting.GetUserRateLimit(c.GetInt("id"), username)
		done := false
		if group == common.CustomTokenGroup && !userOverride {
			checks := make(map[string]func(bool))
			c.Set(customGroupRateChecks, checks)
			defer func() {
				for g, finish := range checks {
					finish(done && g == common.GetContextKeyString(c, constant.ContextKeyUsingGroup) && modelRequestSucceeded(c))
				}
			}()
		} else if _, _, groupOverride := setting.GetGroupRateLimit(group); groupOverride && !userOverride {
			subject += ":" + group
		}

		// 根据存储类型选择并执行限流处理器
		if common.RedisEnabled {
			redisRateLimitHandler(subject, duration, totalMaxCount, successMaxCount)(c)
		} else {
			memoryRateLimitHandler(subject, duration, totalMaxCount, successMaxCount)(c)
		}
		done = true
	}
}

func rateLimitDurationSeconds(durationMinutes int) int64 {
	if durationMinutes <= 0 {
		return 0
	}
	minutes := int64(durationMinutes)
	if minutes > math.MaxInt64/60 {
		return math.MaxInt64
	}
	return minutes * 60
}

func rateLimitCapacity(count int, durationSeconds int64) int64 {
	if count <= 0 || durationSeconds <= 0 {
		return 0
	}
	c := int64(count)
	if c > math.MaxInt64/durationSeconds {
		return math.MaxInt64
	}
	return c * durationSeconds
}

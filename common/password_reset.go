package common

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Scope is the same tenant + normalized address used by the in-memory store.
// Neither the mailbox nor the bearer token should appear in Redis commands.
func passwordResetKey(scope string) string {
	return fmt.Sprintf("password-reset:v1:%x", sha256.Sum256([]byte(scope)))
}

func StorePasswordResetCode(scope, code string) error {
	if !RedisEnabled {
		RegisterVerificationCodeWithKey(scope, code, PasswordResetPurpose)
		return nil
	}
	if RDB == nil || VerificationValidMinutes <= 0 {
		return errors.New("password reset store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	digest := sha256.Sum256([]byte(code))
	return RDB.Set(ctx, passwordResetKey(scope), digest[:], time.Duration(VerificationValidMinutes)*time.Minute).Err()
}

// A wrong token or a late failure of an older delivery must leave the latest
// token intact. Compare and delete together, even across serving processes.
var consumePasswordReset = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
 return redis.call("DEL", KEYS[1])
end
return 0
`)

func ConsumePasswordResetCode(scope, code string) (bool, error) {
	if !RedisEnabled {
		return ConsumeCodeWithKey(scope, code, PasswordResetPurpose), nil
	}
	if RDB == nil {
		return false, errors.New("password reset store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	digest := sha256.Sum256([]byte(code))
	n, err := consumePasswordReset.Run(ctx, RDB, []string{passwordResetKey(scope)}, digest[:]).Int()
	return n == 1, err
}

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

var walletSettlementLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

// Only the frozen snapshot identifies membership wallet fallback. Zero and an
// omitted account ID denote ordinary wallet usage. Invalid candidates fail the read.
var walletOverviewAccountClass = map[string]string{
	"postgres": `CASE
		WHEN json_typeof(snapshot::json) IS DISTINCT FROM 'object' THEN -1
		WHEN snapshot::json -> 'account_id' IS NULL THEN 0
		WHEN json_typeof(snapshot::json -> 'account_id') <> 'number' THEN -1
		WHEN snapshot::json ->> 'account_id' !~ '^(0|-0|[1-9][0-9]{0,18})$' THEN -1
		WHEN (snapshot::json ->> 'account_id')::numeric > 9223372036854775807 THEN -1
		WHEN (snapshot::json ->> 'account_id')::numeric = 0 THEN 0
		ELSE 1
	END`,
	"mysql": `CASE
		WHEN COALESCE(JSON_VALID(snapshot), 0) <> 1 THEN -1
		WHEN JSON_TYPE(snapshot) <> 'OBJECT' THEN -1
		WHEN JSON_EXTRACT(snapshot, '$.account_id') IS NULL THEN 0
		WHEN JSON_TYPE(JSON_EXTRACT(snapshot, '$.account_id')) NOT IN ('INTEGER', 'UNSIGNED INTEGER') THEN -1
		WHEN JSON_UNQUOTE(JSON_EXTRACT(snapshot, '$.account_id')) NOT REGEXP '^(0|-0|[1-9][0-9]{0,18})$' THEN -1
		WHEN CAST(JSON_UNQUOTE(JSON_EXTRACT(snapshot, '$.account_id')) AS DECIMAL(20, 0)) > 9223372036854775807 THEN -1
		WHEN CAST(JSON_UNQUOTE(JSON_EXTRACT(snapshot, '$.account_id')) AS DECIMAL(20, 0)) = 0 THEN 0
		ELSE 1
	END`,
	"sqlite": `CASE
		WHEN COALESCE(json_valid(snapshot), 0) <> 1 THEN -1
		WHEN json_type(snapshot) <> 'object' THEN -1
		WHEN json_type(snapshot, '$.account_id') IS NULL THEN 0
		WHEN json_type(snapshot, '$.account_id') <> 'integer' THEN -1
		WHEN typeof(json_extract(snapshot, '$.account_id')) <> 'integer' THEN -1
		WHEN json_extract(snapshot, '$.account_id') < 0 THEN -1
		WHEN json_extract(snapshot, '$.account_id') = 0 THEN 0
		ELSE 1
	END`,
}

const walletOverviewQuery = `
SELECT users.quota, holds.quota, holds.record_count, settled.quota, holds.invalid, settled.invalid
FROM users
CROSS JOIN (
	SELECT COALESCE(SUM(CASE WHEN account_class = 1 THEN reserved_quota ELSE 0 END), 0) AS quota,
		COUNT(CASE WHEN account_class = 1 THEN 1 END) AS record_count,
		COALESCE(MAX(CASE WHEN account_class < 0 THEN 1 ELSE 0 END), 0) AS invalid
	FROM (
		SELECT reserved_quota, %[1]s AS account_class
		FROM kkai_membership_billing
		WHERE user_id = ? AND billing_scope = ? AND source = ? AND state = 'reserved' AND reserved_quota > 0
	) AS reserved_rows
) AS holds
CROSS JOIN (
	SELECT COALESCE(SUM(CASE WHEN account_class = 1 THEN charged_quota ELSE 0 END), 0) AS quota,
		COALESCE(MAX(CASE WHEN account_class < 0 OR (account_class = 1 AND charged_quota < 0) THEN 1 ELSE 0 END), 0) AS invalid
	FROM (
		SELECT charged_quota, %[1]s AS account_class
		FROM kkai_membership_billing
		WHERE user_id = ? AND billing_scope = ? AND source = ? AND state = 'settled' AND settled_at >= ? AND settled_at < ?
	) AS settled_rows
) AS settled
WHERE users.id = ? AND users.tenant_id = ? AND users.status = ? AND users.auth_version = ? AND users.deleted_at IS NULL
`

func GetWalletUsageOverview(ctx context.Context, identity AuthSessionIdentity, now time.Time) (dto.WalletUsageOverview, error) {
	var result dto.WalletUsageOverview
	if DB == nil {
		return result, errors.New("wallet database is unavailable")
	}
	accountClass, ok := walletOverviewAccountClass[DB.Dialector.Name()]
	if !ok {
		return result, errors.New("wallet database dialect is unsupported")
	}

	localTime := now.In(walletSettlementLocation)
	dayStart := time.Date(localTime.Year(), localTime.Month(), localTime.Day(), 0, 0, 0, 0, walletSettlementLocation)
	asOf := now.Unix()
	settlementEnd := min(dayStart.AddDate(0, 0, 1).Unix(), asOf+1)

	// This primary database statement observes the balance and ledger at one
	// point in time. The current balance already includes each reservation.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var available, reserved, settled, holdCount, invalidHolds, invalidSettled int64
	err := DB.WithContext(ctx).Raw(fmt.Sprintf(walletOverviewQuery, accountClass),
		identity.UserID, MembershipBillingScopeRelay, MembershipWalletSource,
		identity.UserID, MembershipBillingScopeRelay, MembershipWalletSource, dayStart.Unix(), settlementEnd,
		identity.UserID, PlatformTenantID, common.UserStatusEnabled, identity.UserAuthVersion,
	).Row().Scan(&available, &reserved, &holdCount, &settled, &invalidHolds, &invalidSettled)
	if errors.Is(err, sql.ErrNoRows) {
		return result, gorm.ErrRecordNotFound
	}
	if err != nil {
		return result, err
	}
	if invalidHolds != 0 || invalidSettled != 0 {
		return result, errors.New("wallet usage overview ledger is invalid")
	}
	return dto.WalletUsageOverview{
		AsOf:                          asOf,
		AvailableQuota:                strconv.FormatInt(available, 10),
		MemberWalletReservedQuota:     strconv.FormatInt(reserved, 10),
		MemberWalletReservedCount:     holdCount,
		MemberWalletSettledTodayQuota: strconv.FormatInt(settled, 10),
		SettlementDay:                 dayStart.Format(time.DateOnly),
		SettlementTimezone:            walletSettlementLocation.String(),
	}, nil
}

package model

import (
	"errors"
	"math"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupUserUpdateTestState(t *testing.T) {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.Exec("DELETE FROM users").Error)

	oldRedisEnabled := common.RedisEnabled
	oldBatchUpdateEnabled := common.BatchUpdateEnabled
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = oldRedisEnabled
		common.BatchUpdateEnabled = oldBatchUpdateEnabled
	})
}

func createUserBindTestUser(t *testing.T) User {
	t.Helper()
	user := User{
		Username: "bind-test-user",
		Password: "unused-password-hash",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		AffCode:  "bind-test-aff-code",
	}
	require.NoError(t, DB.Create(&user).Error)
	return user
}

func TestUserUpdateDoesNotOverwriteConcurrentAccountingOrTokenChanges(t *testing.T) {
	setupUserUpdateTestState(t)

	user := User{
		Id:              1,
		Username:        "quota-race-user",
		Password:        "password",
		DisplayName:     "before",
		Status:          common.UserStatusEnabled,
		Quota:           1000,
		UsedQuota:       20,
		RequestCount:    3,
		AffCount:        2,
		AffQuota:        800,
		AffHistoryQuota: 1200,
	}
	user.SetAccessToken("0123456789abcdef0123456789abcdef")
	require.NoError(t, DB.Create(&user).Error)

	staleUser, err := GetUserById(user.Id, true)
	require.NoError(t, err)

	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]interface{}{
		"quota":         gorm.Expr("quota - ?", 400),
		"used_quota":    gorm.Expr("used_quota + ?", 400),
		"request_count": gorm.Expr("request_count + ?", 1),
		"aff_count":     gorm.Expr("aff_count + ?", 1),
		"aff_quota":     gorm.Expr("aff_quota - ?", 500),
		"aff_history":   gorm.Expr("aff_history + ?", 500),
		"access_token":  "fedcba9876543210fedcba9876543210",
	}).Error)

	staleUser.DisplayName = "after"
	require.NoError(t, staleUser.Update(false))

	var got User
	require.NoError(t, DB.First(&got, user.Id).Error)
	assert.Equal(t, "after", got.DisplayName)
	assert.Equal(t, int64(600), got.Quota)
	assert.Equal(t, int64(420), got.UsedQuota)
	assert.Equal(t, 4, got.RequestCount)
	assert.Equal(t, 3, got.AffCount)
	assert.Equal(t, 300, got.AffQuota)
	assert.Equal(t, 1700, got.AffHistoryQuota)
	assert.Equal(t, "fedcba9876543210fedcba9876543210", got.GetAccessToken())
}

func TestUsageAccountingSupportsSignedDirectAndBatchDeltas(t *testing.T) {
	setupUserUpdateTestState(t)
	resetBatchUpdateTestState(t)

	user := User{
		Id:           10,
		Username:     "usage-adjustment-user",
		Password:     "password",
		Status:       common.UserStatusEnabled,
		UsedQuota:    1000,
		RequestCount: 3,
	}
	channel := Channel{
		Id:        10,
		Name:      "usage-adjustment-channel",
		Key:       "sk-test",
		Status:    common.ChannelStatusEnabled,
		UsedQuota: 1000,
	}
	require.NoError(t, DB.Create(&user).Error)
	require.NoError(t, DB.Create(&channel).Error)

	UpdateUserUsedQuota(user.Id, -200)
	UpdateUserUsedQuota(user.Id, 50)
	UpdateChannelUsedQuota(channel.Id, -200)
	UpdateChannelUsedQuota(channel.Id, 50)

	var got User
	require.NoError(t, DB.Select("used_quota", "request_count").First(&got, user.Id).Error)
	assert.Equal(t, int64(850), got.UsedQuota)
	assert.Equal(t, 3, got.RequestCount)
	var gotChannel Channel
	require.NoError(t, DB.Select("used_quota").First(&gotChannel, channel.Id).Error)
	assert.Equal(t, int64(850), gotChannel.UsedQuota)

	common.BatchUpdateEnabled = true
	UpdateUserUsedQuota(user.Id, 400)
	UpdateUserUsedQuota(user.Id, -100)
	UpdateChannelUsedQuota(channel.Id, 400)
	UpdateChannelUsedQuota(channel.Id, -100)

	require.NoError(t, DB.Select("used_quota", "request_count").First(&got, user.Id).Error)
	assert.Equal(t, int64(850), got.UsedQuota, "batch deltas must remain queued until flush")
	assert.Equal(t, 3, got.RequestCount)
	require.NoError(t, DB.Select("used_quota").First(&gotChannel, channel.Id).Error)
	assert.Equal(t, int64(850), gotChannel.UsedQuota, "batch deltas must remain queued until flush")

	batchUpdate()
	require.NoError(t, DB.Select("used_quota", "request_count").First(&got, user.Id).Error)
	assert.Equal(t, int64(1150), got.UsedQuota)
	assert.Equal(t, 3, got.RequestCount)
	require.NoError(t, DB.Select("used_quota").First(&gotChannel, channel.Id).Error)
	assert.Equal(t, int64(1150), gotChannel.UsedQuota)
}

func TestUpdateUserSettingOnlyUpdatesSetting(t *testing.T) {
	setupUserUpdateTestState(t)

	user := User{
		Id:           2,
		Username:     "setting-user",
		Password:     "password",
		Status:       common.UserStatusEnabled,
		Quota:        1000,
		UsedQuota:    20,
		RequestCount: 3,
	}
	require.NoError(t, DB.Create(&user).Error)

	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]interface{}{
		"quota":         gorm.Expr("quota - ?", 250),
		"used_quota":    gorm.Expr("used_quota + ?", 250),
		"request_count": gorm.Expr("request_count + ?", 1),
	}).Error)

	require.NoError(t, UpdateUserSetting(user.Id, dto.UserSetting{Language: "zh"}))

	var got User
	require.NoError(t, DB.First(&got, user.Id).Error)
	assert.Equal(t, int64(750), got.Quota)
	assert.Equal(t, int64(270), got.UsedQuota)
	assert.Equal(t, 4, got.RequestCount)
	assert.Equal(t, "zh", got.GetSetting().Language)
}

func TestIncreaseUserQuotaRejectsInt64Overflow(t *testing.T) {
	setupUserUpdateTestState(t)

	user := User{
		Id:       3,
		Username: "quota-overflow-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    math.MaxInt64 - 1,
	}
	require.NoError(t, DB.Create(&user).Error)

	require.NoError(t, IncreaseUserQuota(user.Id, 1, true))
	err := IncreaseUserQuota(user.Id, 1, true)
	require.ErrorIs(t, err, ErrUserQuotaOverflow)
	require.ErrorIs(t, IncreaseUserQuota(999_999, 1, true), gorm.ErrRecordNotFound)

	var stored User
	require.NoError(t, DB.First(&stored, user.Id).Error)
	require.Equal(t, int64(math.MaxInt64), stored.Quota)
}

func TestTransferAffQuotaRejectsInt64Overflow(t *testing.T) {
	setupUserUpdateTestState(t)

	transferQuota := int(common.QuotaPerUnit)
	user := User{
		Id:       4,
		Username: "aff-quota-overflow-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    math.MaxInt64 - int64(transferQuota) + 1,
		AffQuota: transferQuota,
	}
	require.NoError(t, DB.Create(&user).Error)

	err := user.TransferAffQuotaToQuota(transferQuota)
	require.ErrorIs(t, err, ErrUserQuotaOverflow)

	var stored User
	require.NoError(t, DB.First(&stored, user.Id).Error)
	require.Equal(t, user.Quota, stored.Quota)
	require.Equal(t, transferQuota, stored.AffQuota)

	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).
		Update("quota", math.MaxInt64-int64(transferQuota)).Error)
	require.NoError(t, user.TransferAffQuotaToQuota(transferQuota))
	require.NoError(t, DB.First(&stored, user.Id).Error)
	require.Equal(t, int64(math.MaxInt64), stored.Quota)
	require.Zero(t, stored.AffQuota)
}

func TestBatchUserQuotaOverflowPreservesUsageAndRequestCount(t *testing.T) {
	setupUserUpdateTestState(t)

	user := User{
		Id:           5,
		Username:     "batch-quota-overflow-user",
		Password:     "password",
		Status:       common.UserStatusEnabled,
		Quota:        math.MaxInt64,
		UsedQuota:    10,
		RequestCount: 2,
	}
	require.NoError(t, DB.Create(&user).Error)

	updateUserQuotaUsedQuotaAndRequestCount(user.Id, 1, 7, 1)

	var stored User
	require.NoError(t, DB.First(&stored, user.Id).Error)
	require.Equal(t, int64(math.MaxInt64), stored.Quota)
	require.Equal(t, int64(17), stored.UsedQuota)
	require.Equal(t, 3, stored.RequestCount)
}

func TestEnsureEmailAvailableRejectsExistingEmailCaseInsensitive(t *testing.T) {
	setupUserUpdateTestState(t)

	require.NoError(t, DB.Create(&User{
		Username: "existing",
		Password: "old-password",
		Email:    "Taken@Example.com",
		Status:   common.UserStatusEnabled,
	}).Error)

	err := EnsureEmailAvailable(" taken@example.COM ", 0)
	require.ErrorIs(t, err, ErrEmailAlreadyTaken)

	user, err := GetUniqueUserByEmail("TAKEN@example.com")
	require.NoError(t, err)
	assert.Equal(t, "existing", user.Username)

	require.NoError(t, EnsureEmailAvailable("taken@example.com", user.Id))
}

func TestInsertRejectsDuplicateEmailWithoutUniqueIndex(t *testing.T) {
	setupUserUpdateTestState(t)

	require.NoError(t, DB.Create(&User{
		Username: "existing",
		Password: "old-password",
		Email:    "taken@example.com",
		Status:   common.UserStatusEnabled,
	}).Error)

	user := &User{
		Username: "oauth-user",
		Email:    "TAKEN@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}

	err := user.Insert(0)
	require.ErrorIs(t, err, ErrEmailAlreadyTaken)

	var count int64
	require.NoError(t, DB.Model(&User{}).Where("username = ?", "oauth-user").Count(&count).Error)
	assert.Zero(t, count)
}

func TestInsertKeepsBlankPasswordForPasswordlessUser(t *testing.T) {
	setupUserUpdateTestState(t)

	user := &User{
		Username: "passwordless-user",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}

	require.NoError(t, user.Insert(0))

	var stored User
	require.NoError(t, DB.Where("username = ?", user.Username).First(&stored).Error)
	assert.Empty(t, stored.Password)
	assert.NotEmpty(t, stored.GetSetting().SidebarModules)
}

func TestAnnouncementReadSurvivesAStaleProfileUpdate(t *testing.T) {
	setupUserUpdateTestState(t)
	user := createUserBindTestUser(t)
	user.SetSetting(dto.UserSetting{Language: "en"})
	require.NoError(t, UpdateUserSetting(user.Id, user.GetSetting()))
	receipts := AnnouncementReceipts{"notice:abc": {Read: true}}
	_, err := UpdateAnnouncementReceipts(DB, user.Id, map[string]bool{"notice:abc": true}, receipts)
	require.NoError(t, err)
	user.DisplayName = "reader"
	require.NoError(t, user.Update(false))
	stored, err := GetAnnouncementReceipts(DB, user.Id)
	require.NoError(t, err)
	assert.Equal(t, receipts, stored)
	assert.Equal(t, "en", user.GetSetting().Language)
}

func TestUpdateUserBindColumnOnlyTouchesTheBindingColumn(t *testing.T) {
	truncateTables(t)

	user := createUserBindTestUser(t)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]interface{}{
		"role":   common.RoleAdminUser,
		"status": common.UserStatusEnabled,
		"group":  "vip",
	}).Error)

	require.NoError(t, UpdateUserBindColumn(user.Id, "github_id", "gh-12345"))

	reloaded, err := GetUserById(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "gh-12345", reloaded.GitHubId)
	assert.Equal(t, common.RoleAdminUser, reloaded.Role)
	assert.Equal(t, common.UserStatusEnabled, reloaded.Status)
	assert.Equal(t, "vip", reloaded.Group)
}

func TestUpdateUserBindColumnPreservesRestrictiveChange(t *testing.T) {
	truncateTables(t)

	user := createUserBindTestUser(t)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).
		Update("status", common.UserStatusDisabled).Error)
	require.NoError(t, UpdateUserBindColumn(user.Id, "wechat_id", "wx-open-id"))

	reloaded, err := GetUserById(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "wx-open-id", reloaded.WeChatId)
	assert.Equal(t, common.UserStatusDisabled, reloaded.Status)
}

func TestUpdateUserBindColumnRejectsNonWhitelistedColumns(t *testing.T) {
	truncateTables(t)

	user := createUserBindTestUser(t)
	for _, column := range []string{"role", "status", "group", "quota", "username", "password", "id"} {
		assert.Error(t, UpdateUserBindColumn(user.Id, column, "1"), "column %s must be rejected", column)
	}
	assert.Error(t, UpdateUserBindColumn(user.Id, "github_id; DROP TABLE users", "x"))
	assert.Error(t, UpdateUserBindColumn(0, "github_id", "x"))
}

func TestValidateAndFillUsernameOrEmail(t *testing.T) {
	const password = "EmailLoginPassword123"
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)

	for _, test := range []struct {
		name       string
		email      string
		identifier string
		password   string
		status     int
		deleted    bool
		wantErr    error
	}{
		{name: "username", email: "user@example.com", identifier: "email-login-user", password: password},
		{name: "email", email: "user@example.com", identifier: "user@example.com", password: password},
		{name: "mixed case email input", email: "user@example.com", identifier: " User@Example.COM ", password: password},
		{name: "legacy mixed case email", email: "User@Example.COM", identifier: "user@example.com", password: password},
		{name: "wrong password", email: "user@example.com", identifier: "user@example.com", password: "wrong-password", wantErr: ErrInvalidCredentials},
		{name: "disabled user", email: "user@example.com", identifier: "user@example.com", password: password, status: common.UserStatusDisabled, wantErr: ErrInvalidCredentials},
		{name: "deleted user", email: "user@example.com", identifier: "user@example.com", password: password, deleted: true, wantErr: ErrInvalidCredentials},
		{name: "missing user", email: "user@example.com", identifier: "missing@example.com", password: password, wantErr: ErrInvalidCredentials},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUserUpdateTestState(t)
			stored := User{
				Username: "email-login-user",
				Email:    test.email,
				Password: hash,
				Status:   common.UserStatusEnabled,
			}
			if test.status != 0 {
				stored.Status = test.status
			}
			require.NoError(t, DB.Create(&stored).Error)
			if test.deleted {
				require.NoError(t, DB.Delete(&stored).Error)
			}

			loginUser := User{Username: test.identifier, Password: test.password}
			err := loginUser.ValidateAndFill()
			if test.wantErr != nil {
				require.ErrorIs(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, stored.Id, loginUser.Id)
			assert.Equal(t, stored.Username, loginUser.Username)
		})
	}
}

func TestValidateAndFillDoesNotConfuseUsernamesAndDuplicateEmails(t *testing.T) {
	setupUserUpdateTestState(t)
	const password = "EmailLoginPassword123"
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)
	const usernamePassword = "UsernamePassword123"
	usernameHash, err := common.HashAccountPassword(usernamePassword)
	require.NoError(t, err)
	users := []User{
		{Username: "first-user", Email: "shared@example.com", Password: hash, AffCode: "first", Status: common.UserStatusEnabled},
		{Username: "second-user", Email: "SHARED@example.com", Password: hash, AffCode: "second", Status: common.UserStatusEnabled},
		{Username: "email-owner", Email: "name@example.com", Password: hash, AffCode: "email", Status: common.UserStatusEnabled},
		{Username: "name@example.com", Password: usernameHash, AffCode: "username", Status: common.UserStatusEnabled},
	}
	require.NoError(t, DB.Create(&users).Error)

	for _, test := range []struct {
		name       string
		identifier string
		password   string
		wantID     int
	}{
		{name: "ambiguous email", identifier: "shared@example.com", password: password},
		{name: "first duplicate username", identifier: "first-user", password: password, wantID: users[0].Id},
		{name: "second duplicate username", identifier: "second-user", password: password, wantID: users[1].Id},
		{name: "username takes precedence", identifier: "name@example.com", password: usernamePassword, wantID: users[3].Id},
		{name: "wrong username password does not fall back to email", identifier: "name@example.com", password: password},
	} {
		t.Run(test.name, func(t *testing.T) {
			loginUser := User{Username: test.identifier, Password: test.password}
			err := loginUser.ValidateAndFill()
			if test.wantID == 0 {
				require.ErrorIs(t, err, ErrInvalidCredentials)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.wantID, loginUser.Id)
		})
	}
}

func TestValidateAndFillRejectsPasswordlessUser(t *testing.T) {
	setupUserUpdateTestState(t)

	require.NoError(t, DB.Create(&User{
		Username: "passwordless-user",
		Password: "",
		Status:   common.UserStatusEnabled,
	}).Error)

	loginUser := User{
		Username: "passwordless-user",
		Password: "NewPassword123",
	}
	err := loginUser.ValidateAndFill()
	require.ErrorIs(t, err, ErrInvalidCredentials)

	var stored User
	require.NoError(t, DB.Where("username = ?", "passwordless-user").First(&stored).Error)
	assert.Empty(t, stored.Password)
}

func TestExactAccountEmailLookup(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector = sqlite.Open(":memory:")
			emailType := "varchar(80)"
			switch dialect {
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
				emailType += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1) // Keep the temporary users table on one connection.
			previous := DB
			DB = db
			t.Cleanup(func() { DB = previous; assert.NoError(t, sqlDB.Close()) })
			require.NoError(t, db.Exec("CREATE TEMPORARY TABLE users (id integer primary key, tenant_id bigint NOT NULL DEFAULT 0, username varchar(20), email "+emailType+", password varchar(256), status integer, deleted_at timestamp null)").Error)
			password := "test-lookup-password"
			hash, err := common.HashAccountPassword(password)
			require.NoError(t, err)
			const domain = "@" + "example.test"
			address := "cafe" + domain
			for i, local := range []string{"café", "cafè"} {
				require.NoError(t, db.Exec("INSERT INTO users (id, email) VALUES (?, ?)", i+1, local+domain).Error)
			}
			require.NoError(t, db.Exec("INSERT INTO users (id, tenant_id, email) VALUES (10, 7, ?)", address).Error)
			lookup := User{Email: address}
			require.ErrorIs(t, lookup.FillUserByEmail(), ErrEmailNotFound)
			require.NoError(t, db.Exec("INSERT INTO users (id, username, email, password, status) VALUES (3, ?, ?, ?, ?)", "member", address, hash, common.UserStatusEnabled).Error)
			require.NoError(t, lookup.FillUserByEmail())
			assert.Equal(t, 3, lookup.Id)
			for _, identifier := range []string{"member", "CAFE" + domain} {
				login := User{Username: identifier, Password: password}
				require.NoError(t, login.ValidateAndFill())
				assert.Equal(t, 3, login.Id)
			}
			require.NoError(t, db.Exec("INSERT INTO users (id, email) VALUES (4, ?)", address).Error)
			require.ErrorIs(t, lookup.FillUserByEmail(), ErrEmailAmbiguous)
			login := User{Username: address, Password: password}
			require.ErrorIs(t, login.ValidateAndFill(), ErrInvalidCredentials)
		})
	}
}

func TestResetUserPasswordByEmailRequiresSingleActiveMatch(t *testing.T) {
	setupUserUpdateTestState(t)
	require.NoError(t, DB.AutoMigrate(&UserSession{}))

	require.NoError(t, DB.Create(&User{
		Username: "duplicate-1",
		Password: "old-1",
		Email:    "legacy@example.com",
		AffCode:  "dupe1",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, DB.Create(&User{
		Username: "duplicate-2",
		Password: "old-2",
		Email:    "LEGACY@example.com",
		AffCode:  "dupe2",
		Status:   common.UserStatusEnabled,
	}).Error)

	err := ResetUserPasswordByEmail("legacy@example.com", "NewPassword123")
	require.ErrorIs(t, err, ErrEmailAmbiguous)

	var duplicates []User
	require.NoError(t, DB.Where("LOWER(email) = ?", "legacy@example.com").Order("username asc").Find(&duplicates).Error)
	require.Len(t, duplicates, 2)
	assert.Equal(t, "old-1", duplicates[0].Password)
	assert.Equal(t, "old-2", duplicates[1].Password)

	require.NoError(t, DB.Create(&User{
		Username: "unique",
		Password: "old",
		Email:    "unique@example.com",
		AffCode:  "unique",
		Status:   common.UserStatusEnabled,
	}).Error)

	require.NoError(t, ResetUserPasswordByEmail("UNIQUE@example.com", "NewPassword123"))

	var unique User
	require.NoError(t, DB.Where("username = ?", "unique").First(&unique).Error)
	assert.True(t, common.ValidatePasswordAndHash("NewPassword123", unique.Password))

	err = ResetUserPasswordByEmail("missing@example.com", "NewPassword123")
	require.True(t, errors.Is(err, ErrEmailNotFound))
}

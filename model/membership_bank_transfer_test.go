package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupMembershipBankTransfer(t *testing.T) (int, int, MembershipBankInput) {
	t.Helper()
	user, catalog := setupMembershipPaymentTest(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &SubscriptionOrder{}, &WalletPaymentReceipt{}))
	root := createReserveTestUser(t, 0)
	require.NoError(t, DB.Model(&root).Update("role", common.RoleRootUser).Error)
	return root.Id, user.Id, MembershipBankInput{TierID: "gold", ReleaseID: catalog.ReleaseID, AmountMinor: 1000, Currency: "CNY", ReceiptID: " ccb-0918 ", Payer: "Example Co", OperationID: strings.Repeat("a", 32), Confirmed: true}
}

func TestMembershipBankTransferLifecycle(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	order, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	require.Equal(t, MembershipOrderSuccess, order.Status)
	assert.Equal(t, "CCB-0918", order.ReceiptID)
	assert.Equal(t, MembershipBankTransfer, order.ActualProvider)
	assert.Equal(t, int64(1000), order.ActualAmountMinor)
	require.NotNil(t, order.ReceiptKey)
	assert.Equal(t, "bank_transfer:CCB-0918", *order.ReceiptKey)
	repeated, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	assert.Equal(t, order.ID, repeated.ID)
	original := input
	other := createReserveTestUser(t, 0)
	input.OperationID = strings.Repeat("b", 32)
	_, err = ConfirmMembershipBankTransfer(actor, other.Id, input)
	require.ErrorIs(t, err, ErrBankTransferUsed)
	_, err = ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferUsed)
	var account MembershipAccount
	require.NoError(t, DB.First(&account, order.AccountID).Error)
	assert.Equal(t, int64(100), account.AmountTotal)
	assert.Equal(t, order.PaidAt+30*86400, account.ExpiresAt)
	require.NoError(t, DB.Model(&account).Updates(map[string]any{"amount_used": 20, "amount_reserved": 5, "expires_at": order.PaidAt + 60}).Error)
	input.TierID, input.AmountMinor, input.ReceiptID = "king", 3000, "CCB-0919"
	_, err = ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrMembershipConflict)
	input.ExpectedAccountID, input.ExpectedRevision = account.ID, account.Revision
	upgrade, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	var terms MembershipOrderTerms
	require.NoError(t, common.UnmarshalJsonStr(upgrade.Terms, &terms))
	require.NotNil(t, terms.BankTransfer)
	assert.Equal(t, "upgrade", terms.Action)
	assert.Equal(t, "Example Co", terms.BankTransfer.Payer)
	assert.Equal(t, actor, terms.BankTransfer.ActorID)
	assert.Equal(t, int64(80), terms.BankTransfer.CarriedQuota)
	require.NoError(t, DB.First(&account, order.AccountID).Error)
	assert.Equal(t, "king", account.TierID)
	assert.Equal(t, int64(375), account.Available())
	assert.Equal(t, upgrade.PaidAt+2592000, account.ExpiresAt)
	input.OperationID, input.ReceiptID = strings.Repeat("c", 32), "CCB-0920"
	input.ExpectedRevision = account.Revision
	downgrade := input
	downgrade.TierID, downgrade.AmountMinor = "gold", 1000
	_, err = ConfirmMembershipBankTransfer(actor, uid, downgrade)
	require.ErrorIs(t, err, ErrMembershipConflict)
	renew, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	assert.Equal(t, order.AccountID, renew.AccountID)
	require.NoError(t, DB.First(&account, order.AccountID).Error)
	assert.Equal(t, int64(675), account.Available())
	assert.Equal(t, int64(5), account.AmountReserved)
	var user User
	require.NoError(t, DB.First(&user, uid).Error)
	assert.Equal(t, int64(500), user.Quota)
	original.ReceiptID = "CCB-0921"
	_, err = ConfirmMembershipBankTransfer(actor, uid, original)
	require.ErrorIs(t, err, ErrBankTransferUsed)
	var count int64
	require.NoError(t, DB.Model(&MembershipPaymentReceipt{}).Where("status = ?", MembershipOrderSuccess).Count(&count).Error)
	assert.Equal(t, int64(3), count)
	require.NoError(t, DB.Model(&TopUp{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestMembershipBankTransferGuards(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	_, err := ConfirmMembershipBankTransfer(uid, uid, input)
	require.ErrorIs(t, err, ErrMembershipInvalidInput)
	for _, tc := range []struct {
		name   string
		change func(*MembershipBankInput)
		want   error
	}{
		{"amount", func(i *MembershipBankInput) { i.AmountMinor++ }, ErrMembershipInvalidInput},
		{"currency", func(i *MembershipBankInput) { i.Currency = "USD" }, ErrMembershipInvalidInput},
		{"confirmation", func(i *MembershipBankInput) { i.Confirmed = false }, ErrMembershipInvalidInput},
		{"payer", func(i *MembershipBankInput) { i.Payer = " " }, ErrMembershipInvalidInput},
		{"receipt", func(i *MembershipBankInput) { i.ReceiptID = "" }, ErrMembershipInvalidInput},
		{"stale catalog", func(i *MembershipBankInput) { i.ReleaseID++ }, ErrMembershipConflict},
		{"unknown tier", func(i *MembershipBankInput) { i.TierID = "missing" }, ErrMembershipInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := input
			tc.change(&invalid)
			_, err := ConfirmMembershipBankTransfer(actor, uid, invalid)
			require.ErrorIs(t, err, tc.want)
		})
	}
	require.NoError(t, DB.Create(&WalletPaymentReceipt{TransactionID: "ccb-0918", ReceiptKey: "wallet-1"}).Error)
	_, err = ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferUsed)
	input.ReceiptID = "CCB-0922"
	pending := createMembershipPaymentTestOrder(t, uid, &MembershipCatalog{ReleaseID: input.ReleaseID}, "online-pending")
	_, err = ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferBlocked)
	stored, err := GetMembershipOrder(pending.TradeNo, uid)
	require.NoError(t, err)
	assert.Equal(t, MembershipOrderPending, stored.Status)
	var count int64
	require.NoError(t, DB.Model(&MembershipAccount{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&MembershipOrder{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestMembershipBankTransferRechecksEligibilityAtConfirmation(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	for _, tc := range []struct {
		name            string
		id              int
		column          string
		value, original int
		want            error
	}{
		{"operator demoted", actor, "role", common.RoleAdminUser, common.RoleRootUser, ErrMembershipInvalidInput},
		{"operator disabled", actor, "status", common.UserStatusDisabled, common.UserStatusEnabled, ErrMembershipInvalidInput},
		{"customer disabled", uid, "status", common.UserStatusDisabled, common.UserStatusEnabled, ErrMembershipConflict},
		{"customer promoted", uid, "role", common.RoleAdminUser, common.RoleCommonUser, ErrMembershipConflict},
		{"customer moved to tenant", uid, "tenant_id", 21, int(PlatformTenantID), ErrMembershipConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, DB.Model(&User{}).Where("id = ?", tc.id).Update(tc.column, tc.value).Error)
			t.Cleanup(func() {
				require.NoError(t, DB.Model(&User{}).Where("id = ?", tc.id).Update(tc.column, tc.original).Error)
			})
			_, err := ConfirmMembershipBankTransfer(actor, uid, input)
			require.ErrorIs(t, err, tc.want)
		})
	}
	var count int64
	for _, table := range []any{&MembershipOrder{}, &MembershipPaymentReceipt{}, &MembershipAccount{}} {
		require.NoError(t, DB.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
}

func TestMembershipBankTransferReceiptCollisionRollsBack(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	require.NoError(t, DB.Create(&MembershipPaymentReceipt{ReceiptKey: "bank_transfer:CCB-0918", OrderID: 900, Status: MembershipOrderSuccess}).Error)
	_, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferUsed)
	var count int64
	require.NoError(t, DB.Model(&MembershipOrder{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&MembershipAccount{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestMembershipBankTransferDoesNotCarryExpiredQuota(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	first, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&MembershipAccount{}).Where("id = ?", first.AccountID).Update("expires_at", common.GetTimestamp()-1).Error)
	input.OperationID, input.ReceiptID = strings.Repeat("f", 32), "TX-EXPIRED"
	second, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	assert.NotEqual(t, first.AccountID, second.AccountID)
	self, err := GetMembershipSelf(uid)
	require.NoError(t, err)
	require.NotNil(t, self.Account)
	assert.Equal(t, int64(100), self.Account.Available())
}

func TestMembershipBankTransferBlocksUnresolvedOrders(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	existing := MembershipOrder{TradeNo: "online-exception", UserID: uid, Status: MembershipOrderException, PaidAt: common.GetTimestamp()}
	require.NoError(t, DB.Create(&existing).Error)
	_, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferBlocked)
	require.NoError(t, DB.Model(&existing).Update("resolved_at", common.GetTimestamp()).Error)
	require.NoError(t, DB.Create(&UserSubscription{UserId: uid, Status: "active", EndTime: common.GetTimestamp() + 3600}).Error)
	_, err = ConfirmMembershipBankTransfer(actor, uid, input)
	require.ErrorIs(t, err, ErrBankTransferBlocked)
}

func TestMembershipBankTransferCannotEnterWalletOrOnlineCheckout(t *testing.T) {
	actor, uid, input := setupMembershipBankTransfer(t)
	order, err := ConfirmMembershipBankTransfer(actor, uid, input)
	require.NoError(t, err)
	receipt := walletReceiptFor(&TopUp{Id: 1, PaymentProvider: MembershipBankTransfer, ProviderAccountRef: "bank", ProviderEnvironment: "prod", Currency: "CNY", CurrencyExponent: 2}, order.ReceiptID)
	_, err = SaveWalletPaymentReceipt(&receipt)
	require.ErrorIs(t, err, ErrResellerFinanceInvalidInput)
	_, err = CreateMembershipOrder(MembershipOrderInput{UserID: uid, ReleaseID: input.ReleaseID, TierID: input.TierID, TradeNo: "online", Provider: MembershipBankTransfer, ExpiresAt: common.GetTimestamp() + 60})
	require.ErrorIs(t, err, ErrMembershipInvalidInput)
	_, err = CompleteMembershipPayment(MembershipPaymentInput{TradeNo: order.TradeNo, Provider: PaymentProviderStripe, ReceiptID: "online-receipt", AmountMinor: input.AmountMinor, Currency: "CNY", OneTime: true, Paid: true})
	require.ErrorIs(t, err, ErrMembershipInvalidInput)
	var receipts []MembershipPaymentReceipt
	require.NoError(t, DB.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, order.ReceiptID, receipts[0].ReceiptID)
}

package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMembershipBankTransferAPI(t *testing.T) {
	db, fixture := membershipEpayFixture(t)
	oldLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = oldLogDB })
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionOrder{}, &model.AuditLog{}))
	require.NoError(t, db.Create(&model.User{Id: 8, Username: "customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "member8", Quota: 999, Email: "c@example.test"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9, Username: "operator", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AffCode: "root9"}).Error)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("id", 9); c.Set("role", common.RoleRootUser) })
	engine.GET("/users/:id/bank-transfer", AdminMembershipBankOptions)
	engine.POST("/users/:id/bank-transfer", AdminConfirmMembershipBankTransfer)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/users/8/bank-transfer", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var preview struct {
		Data struct {
			UserID    int                      `json:"user_id"`
			Tiers     []model.MembershipTier   `json:"tiers"`
			ReleaseID int64                    `json:"release_id"`
			Account   *model.MembershipAccount `json:"account"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &preview))
	require.Equal(t, 8, preview.Data.UserID)
	require.Len(t, preview.Data.Tiers, 1)
	assert.Empty(t, preview.Data.Account)
	assert.Equal(t, fixture.ReleaseID, preview.Data.ReleaseID)
	tier := preview.Data.Tiers[0]
	input := model.MembershipBankInput{TierID: tier.ID, ReleaseID: preview.Data.ReleaseID, AmountMinor: tier.PriceMinor, Currency: tier.Currency, ReceiptID: "A12345", Payer: "Example Funds", Confirmed: true, OperationID: "11111111222233334444555555555555"}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/users/8/bank-transfer", bytes.NewReader(payload)))
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"status":"success"`)
	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "membership.bank_transfer.purchase").First(&audit).Error)
	assert.Equal(t, 9, audit.UserId)
	assert.True(t, audit.Success)
	self, err := model.GetMembershipSelf(8)
	require.NoError(t, err)
	require.NotNil(t, self.Account)
	assert.Equal(t, tier.Quota, self.Account.Available())
	assert.Equal(t, tier.ID, self.Account.TierID)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/users/7/bank-transfer", bytes.NewReader(payload)))
	require.Equal(t, 409, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "membership_transfer_used")
}

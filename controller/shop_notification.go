package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type shopNotificationInput struct {
	EmailEnabled        *bool   `json:"email_enabled"`
	Email               *string `json:"email"`
	PushPlusEnabled     *bool   `json:"pushplus_enabled"`
	PushPlusToken       string  `json:"pushplus_token,omitempty"`
	ClearPushPlusToken  bool    `json:"clear_pushplus_token,omitempty"`
	ManualPaid          *bool   `json:"manual_paid"`
	BuyerInputCompleted *bool   `json:"buyer_input_completed"`
	AftersaleCreated    *bool   `json:"aftersale_created"`
}

func (in shopNotificationInput) settings(previous *model.ShopNotificationSettings) (*model.ShopNotificationSettings, error) {
	if in.EmailEnabled == nil || in.Email == nil || in.PushPlusEnabled == nil || in.ManualPaid == nil || in.BuyerInputCompleted == nil || in.AftersaleCreated == nil {
		return nil, model.ErrShopInvalid
	}
	next := model.ShopNotificationSettings{
		EmailEnabled: *in.EmailEnabled, Email: strings.TrimSpace(*in.Email),
		PushPlusEnabled: *in.PushPlusEnabled, ManualPaid: *in.ManualPaid,
		BuyerInputCompleted: *in.BuyerInputCompleted, AftersaleCreated: *in.AftersaleCreated,
	}
	if (next.EmailEnabled || next.PushPlusEnabled) && !next.ManualPaid && !next.BuyerInputCompleted && !next.AftersaleCreated {
		return nil, model.ErrShopInvalid
	}
	if (next.EmailEnabled || next.Email != "") && !service.ValidShopNotificationEmail(next.Email) {
		return nil, model.ErrShopInvalid
	}
	if next.EmailEnabled && (previous == nil || !previous.EmailEnabled || previous.Email != next.Email) && !service.ShopNotificationEmailConfigured() {
		return nil, errShopNotificationEmailUnavailable
	}
	token := strings.TrimSpace(in.PushPlusToken)
	switch {
	case in.ClearPushPlusToken:
		if token != "" || next.PushPlusEnabled {
			return nil, model.ErrShopInvalid
		}
	case token != "":
		secret, err := service.SealShopPushPlusToken(token)
		if err != nil {
			return nil, err
		}
		next.PushPlusToken = secret
	case previous != nil:
		next.PushPlusToken = previous.PushPlusToken
	}
	if next.PushPlusEnabled && (next.PushPlusToken.Ciphertext == "" || next.PushPlusToken.KeyVersion == "") {
		return nil, model.ErrShopInvalid
	}
	return &next, nil
}

func QueueShopNotificationTest(c *gin.Context) {
	var in struct {
		ExpectedVersion string `json:"expected_version"`
	}
	if !shopBind(c, &in, 1024) {
		return
	}
	command, ok := shopCommand(c, in, "notification-test", "1", in.ExpectedVersion)
	if !ok {
		return
	}
	if err := model.QueueShopNotificationTest(shopDB(c), command); err != nil {
		shopModelError(c, err)
		return
	}
	shopSuccess(c, 202, gin.H{"queued": true})
}

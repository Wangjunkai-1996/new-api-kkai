package controller

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
)

type membershipPaymentMethod struct {
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Name     string `json:"name"`
}

type membershipCheckout struct {
	PaymentURL string            `json:"payment_url,omitempty"`
	SubmitURL  string            `json:"submit_url,omitempty"`
	FormFields map[string]string `json:"form_fields,omitempty"`
}

func validateMembershipCheckout(checkout *membershipCheckout) error {
	if checkout == nil || (checkout.PaymentURL == "" && checkout.SubmitURL == "") {
		return errors.New("membership checkout URL is unavailable")
	}
	for _, raw := range []string{checkout.PaymentURL, checkout.SubmitURL} {
		if raw == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
			return errors.New("membership checkout URL must use HTTPS")
		}
	}
	if checkout.SubmitURL == "" && len(checkout.FormFields) > 0 {
		return errors.New("membership checkout form is missing its submit URL")
	}
	return nil
}

func membershipStripeEnvironment(apiKey string) string {
	key := strings.ToLower(strings.TrimSpace(apiKey))
	switch {
	case strings.HasPrefix(key, "sk_test_"), strings.HasPrefix(key, "rk_test_"):
		return "test"
	case strings.HasPrefix(key, "sk_live_"), strings.HasPrefix(key, "rk_live_"):
		return "prod"
	default:
		return ""
	}
}

func obtainMembershipCheckout(ctx context.Context, order *model.MembershipOrder) (*membershipCheckout, error) {
	var epaySnapshot *service.MembershipEpaySnapshot
	if order.Provider == model.PaymentProviderEpay {
		var err error
		epaySnapshot, err = service.MembershipEpayGateway(ctx, order)
		if err != nil {
			return nil, err
		}
	}
	claimed, create, err := model.ClaimMembershipCheckout(order.TradeNo, order.UserID)
	if err != nil {
		return nil, err
	}
	*order = *claimed
	if !create {
		var checkout membershipCheckout
		if err := common.UnmarshalJsonStr(order.CheckoutData, &checkout); err != nil {
			return nil, err
		}
		if err := validateMembershipCheckout(&checkout); err != nil {
			return nil, err
		}
		if epaySnapshot != nil && epaySnapshot.EpayRSA != nil {
			// Refresh only the timestamp and signature. In particular, preserve
			// the original notification and return URLs across configuration changes.
			fields := checkout.FormFields
			client, err := epaySnapshot.EpayRSA.Client(epaySnapshot.APIURL, epaySnapshot.MerchantID, epaySnapshot.APIKey)
			if err != nil {
				return nil, service.ErrMembershipPaymentUnavailable
			}
			if checkout.PaymentURL != "" || checkout.SubmitURL != client.BaseUrl.JoinPath(epay.PurchaseRSAUrl).String() ||
				fields["pid"] != epaySnapshot.MerchantID || fields["out_trade_no"] != order.TradeNo ||
				fields["type"] != order.PaymentMethod || fields["sign_type"] != epay.SignTypeRSA ||
				fields["money"] != decimal.NewFromInt(order.AmountMinor).Shift(-2).StringFixed(2) {
				return nil, service.ErrMembershipPaymentEvidence
			}
			// The merchant signed this saved request. Verify it with the merchant public key.
			// The SDK reports an expired timestamp only after verifying the signature.
			key, err := epay.ParseRSAPrivateKey(client.Config.MerchantPrivateKey)
			if err != nil {
				return nil, service.ErrMembershipPaymentUnavailable
			}
			client.Config.PlatformPublicKey = base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&key.PublicKey))
			verified, err := client.Verify(fields)
			if !errors.Is(err, epay.ErrInvalidTimestamp) && (err != nil || verified == nil || !verified.VerifyStatus) {
				return nil, service.ErrMembershipPaymentEvidence
			}
			checkout.FormFields, err = client.SignParams(fields)
			if err != nil {
				return nil, err
			}
		}
		return &checkout, nil
	}
	checkout, err := createMembershipCheckout(ctx, order)
	if err == nil {
		err = validateMembershipCheckout(checkout)
	}
	var data []byte
	if err == nil {
		data, err = common.Marshal(checkout)
	}
	if err == nil {
		err = model.SaveMembershipCheckoutClaim(order.TradeNo, order.CheckoutStartedAt, string(data))
	}
	if err != nil {
		// Remote providers may have created a payable session even when their
		// response or our persistence failed, so their claims must be retained.
		if order.Provider == model.PaymentProviderEpay {
			// Purchase only signs a local form; no provider session can exist yet.
			// Release this claim so corrected configuration can be retried.
			err = errors.Join(err, model.ReleaseMembershipEpayCheckout(order.TradeNo, order.CheckoutStartedAt))
		}
		return nil, err
	}
	order.CheckoutState, order.CheckoutData = "ready", string(data)
	return checkout, nil
}

func membershipPaymentMethods(tier model.MembershipTier) []membershipPaymentMethod {
	methods := make([]membershipPaymentMethod, 0)
	if !operation_setting.IsPaymentComplianceConfirmed() {
		return methods
	}
	if tier.Currency == "CNY" && strings.TrimSpace(operation_setting.EpayKey) != "" && GetEpayClient() != nil && service.MembershipPaymentReconcileEnabled() && service.MembershipPaymentFulfillEnabled() && service.WalletPaymentSecretsReady() && model.MembershipPaymentSchemaAvailable() {
		for _, method := range operation_setting.PayMethods {
			kind := method["type"]
			if kind == "" || kind == model.PaymentMethodStripe || kind == model.PaymentMethodCreem || kind == model.PaymentMethodWaffo || kind == model.PaymentMethodWaffoPancake || kind == model.PaymentMethodBalance {
				continue
			}
			methods = append(methods, membershipPaymentMethod{Provider: model.PaymentProviderEpay, Method: kind, Name: method["name"]})
		}
	}
	if membershipStripeEnvironment(setting.StripeApiSecret) != "" && setting.StripeWebhookSecret != "" {
		methods = append(methods, membershipPaymentMethod{Provider: model.PaymentProviderStripe, Method: model.PaymentMethodStripe, Name: "Stripe"})
	}
	if tier.PaymentProducts[model.PaymentProviderCreem] != "" && setting.CreemApiKey != "" && setting.CreemWebhookSecret != "" {
		methods = append(methods, membershipPaymentMethod{Provider: model.PaymentProviderCreem, Method: model.PaymentMethodCreem, Name: "Creem"})
	}
	if tier.Currency == "USD" && tier.PaymentProducts[model.PaymentProviderWaffoPancake] != "" && setting.WaffoPancakeMerchantID != "" && setting.WaffoPancakePrivateKey != "" && setting.WaffoPancakeStoreID != "" {
		methods = append(methods, membershipPaymentMethod{Provider: model.PaymentProviderWaffoPancake, Method: model.PaymentMethodWaffoPancake, Name: "Waffo Pancake"})
	}
	return methods
}

func createMembershipCheckout(ctx context.Context, order *model.MembershipOrder) (*membershipCheckout, error) {
	if order.Status != model.MembershipOrderPending || order.ExpiresAt <= time.Now().Unix() {
		return nil, model.ErrMembershipConflict
	}
	var terms model.MembershipOrderTerms
	if err := common.UnmarshalJsonStr(order.Terms, &terms); err != nil {
		return nil, err
	}
	user, err := model.GetUserById(order.UserID, false)
	if err != nil {
		return nil, err
	}
	returnURL := paymentReturnPath("/membership?order=" + url.QueryEscape(order.TradeNo))
	switch order.Provider {
	case model.PaymentProviderEpay:
		if order.Currency != "CNY" {
			return nil, errors.New("Epay membership payments require CNY")
		}
		snapshot, err := service.MembershipEpayGateway(ctx, order)
		if err != nil {
			return nil, err
		}
		client, err := snapshot.EpayRSA.Client(snapshot.APIURL, snapshot.MerchantID, snapshot.APIKey)
		if err != nil {
			return nil, service.ErrMembershipPaymentUnavailable
		}
		notifyURL, err := service.MembershipNotifyURL()
		if err != nil {
			return nil, err
		}
		redirect, err := url.Parse(returnURL)
		if err != nil {
			return nil, err
		}
		name := "Membership: " + strings.ReplaceAll(terms.Tier.Name, "&", "＆")
		uri, fields, err := client.Purchase(&epay.PurchaseArgs{Type: order.PaymentMethod, ServiceTradeNo: order.TradeNo, Name: name, Money: decimal.NewFromInt(order.AmountMinor).Div(decimal.NewFromInt(100)).StringFixed(2), Device: epay.PC, NotifyUrl: notifyURL, ReturnUrl: redirect})
		if err != nil {
			return nil, err
		}
		return &membershipCheckout{SubmitURL: uri, FormFields: fields}, nil
	case model.PaymentProviderStripe:
		params := &stripe.CheckoutSessionParams{
			ClientReferenceID: stripe.String(order.TradeNo), Mode: stripe.String(string(stripe.CheckoutSessionModePayment)),
			SuccessURL: stripe.String(returnURL), CancelURL: stripe.String(returnURL), AllowPromotionCodes: stripe.Bool(false),
			ExpiresAt: stripe.Int64(order.ExpiresAt),
			LineItems: []*stripe.CheckoutSessionLineItemParams{{Quantity: stripe.Int64(1), PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency: stripe.String(strings.ToLower(order.Currency)), UnitAmount: stripe.Int64(order.AmountMinor),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{Name: stripe.String(terms.Tier.Name)},
			}}},
		}
		params.AddMetadata("membership_tier_id", terms.Tier.ID)
		params.AddMetadata("membership_release_id", strconv.FormatInt(terms.ReleaseID, 10))
		params.Context = ctx
		params.SetIdempotencyKey(order.TradeNo)
		if user.StripeCustomer != "" {
			params.Customer = stripe.String(user.StripeCustomer)
		} else if user.Email != "" {
			params.CustomerEmail = stripe.String(user.Email)
		}
		client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: setting.StripeApiSecret}
		checkout, err := client.New(params)
		if err != nil {
			return nil, err
		}
		if checkout.URL == "" {
			return nil, errors.New("Stripe returned an empty checkout URL")
		}
		return &membershipCheckout{PaymentURL: checkout.URL}, nil
	case model.PaymentProviderCreem:
		productID := terms.Tier.PaymentProducts[model.PaymentProviderCreem]
		if err := validateMembershipCreemProduct(ctx, productID, order.AmountMinor, order.Currency); err != nil {
			return nil, err
		}
		link, err := genCreemLink(ctx, order.TradeNo, &CreemProduct{ProductId: productID, Name: terms.Tier.Name, Price: decimal.NewFromInt(order.AmountMinor).Div(decimal.NewFromInt(100)).InexactFloat64(), Currency: order.Currency}, user.Email, user.Username)
		if err != nil {
			return nil, err
		}
		return &membershipCheckout{PaymentURL: link}, nil
	case model.PaymentProviderWaffoPancake:
		if order.Currency != "USD" {
			return nil, errors.New("Waffo Pancake membership payments require USD")
		}
		productID := terms.Tier.PaymentProducts[model.PaymentProviderWaffoPancake]
		catalog, err := service.ListWaffoPancakeCatalog(ctx, setting.WaffoPancakeMerchantID, setting.WaffoPancakePrivateKey)
		if err != nil {
			return nil, err
		}
		found := false
		for _, store := range catalog.Stores {
			if store.ID != setting.WaffoPancakeStoreID {
				continue
			}
			for _, product := range store.OnetimeProducts {
				if product.ID == productID {
					found = true
				}
			}
		}
		if !found {
			return nil, errors.New("Pancake product must be an active one-time product in the configured store")
		}
		expires := int(order.ExpiresAt - time.Now().Unix())
		checkout, err := service.CreateWaffoPancakeCheckoutSession(ctx, &service.WaffoPancakeCreateSessionParams{
			ProductID: productID, BuyerIdentity: service.WaffoPancakeBuyerIdentityFromUserID(user.Id), BuyerEmail: getWaffoPancakeBuyerEmail(user),
			PriceSnapshot: &service.WaffoPancakePriceSnapshot{Amount: decimal.NewFromInt(order.AmountMinor).Div(decimal.NewFromInt(100)).StringFixed(2), TaxCategory: "saas"}, ExpiresInSeconds: &expires, OrderMerchantExternalID: order.TradeNo,
			Metadata: map[string]string{"membership_product_id": productID, "membership_tier_id": terms.Tier.ID, "membership_release_id": strconv.FormatInt(terms.ReleaseID, 10)},
		})
		if err != nil {
			return nil, err
		}
		return &membershipCheckout{PaymentURL: checkout.CheckoutURL}, nil
	default:
		return nil, errors.New("unsupported membership payment provider")
	}
}

func validateMembershipCreemProduct(ctx context.Context, productID string, amount int64, currency string) error {
	if productID == "" {
		return errors.New("Creem product is not configured")
	}
	base := "https://api.creem.io"
	if setting.CreemTestMode {
		base = "https://test-api.creem.io"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/products?product_id="+url.QueryEscape(productID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", setting.CreemApiKey)
	response, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("Creem product verification failed")
	}
	var product struct {
		ID          string `json:"id"`
		Price       int64  `json:"price"`
		Currency    string `json:"currency"`
		BillingType string `json:"billing_type"`
	}
	if err := common.DecodeJson(io.LimitReader(response.Body, 1<<20), &product); err != nil {
		return err
	}
	if product.ID != productID || product.BillingType != "onetime" || product.Price != amount || !strings.EqualFold(product.Currency, currency) {
		return errors.New("Creem product must be one-time and match the frozen membership price and currency")
	}
	return nil
}

func ResumeMembershipPayment(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	if c.GetInt("id") <= 0 {
		membershipAPIError(c, model.ErrMembershipInvalidInput)
		return
	}
	order, err := model.GetMembershipOrder(c.Param("trade_no"), c.GetInt("id"))
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	if order.Provider == model.PaymentProviderEpay && (!service.MembershipPaymentReconcileEnabled() || !service.MembershipPaymentFulfillEnabled()) {
		membershipAPIError(c, service.ErrMembershipPaymentUnavailable)
		return
	}
	checkout, err := obtainMembershipCheckout(c.Request.Context(), order)
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	view, err := membershipOrderResponse(order, false)
	if err != nil {
		membershipAPIError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"order": view, "trade_no": order.TradeNo, "status": order.Status, "payment_url": checkout.PaymentURL, "submit_url": checkout.SubmitURL, "form_fields": checkout.FormFields})
}

func membershipMoneyMinor(value string) (int64, error) {
	money, err := decimal.NewFromString(value)
	if err != nil {
		return 0, err
	}
	minor := money.Mul(decimal.NewFromInt(100))
	if !minor.IsPositive() || !minor.Equal(minor.Truncate(0)) || minor.GreaterThan(decimal.NewFromInt(99999999999999)) {
		return 0, errors.New("invalid payment amount")
	}
	return minor.IntPart(), nil
}

func MembershipEpayNotify(c *gin.Context) {
	if err := c.Request.ParseForm(); err != nil {
		logger.LogWarn(c.Request.Context(), "membership_payment callback rejected: invalid_form")
		c.String(http.StatusOK, "fail")
		return
	}
	values := c.Request.URL.Query()
	if c.Request.Method == http.MethodPost {
		values = c.Request.PostForm
	}
	params := make(map[string]string, len(values))
	for key, values := range values {
		if len(values) != 1 {
			logger.LogWarn(c.Request.Context(), "membership_payment callback rejected: duplicate_parameter")
			c.String(http.StatusOK, "fail")
			return
		}
		params[key] = values[0]
	}
	if err := service.HandleMembershipEpayCallback(c.Request.Context(), params); err != nil {
		category := "verification_unavailable"
		if errors.Is(err, service.ErrMembershipPaymentEvidence) || errors.Is(err, model.ErrMembershipNotFound) {
			category = "verification_rejected"
		}
		logger.LogWarn(c.Request.Context(), "membership_payment callback rejected: "+category)
		c.String(http.StatusOK, "fail")
		return
	}
	logger.LogInfo(c.Request.Context(), "membership_payment callback accepted for merchant verification")
	c.String(http.StatusOK, "success")
}

func completeMembershipStripe(event stripe.Event) error {
	tradeNo := event.GetObjectValue("client_reference_id")
	order, err := model.GetMembershipOrder(tradeNo, 0)
	if err != nil {
		return err
	}
	var terms model.MembershipOrderTerms
	termsErr := common.UnmarshalJsonStr(order.Terms, &terms)
	amount, err := strconv.ParseInt(event.GetObjectValue("amount_total"), 10, 64)
	validation := ""
	if err != nil || amount <= 0 {
		validation = "invalid provider amount"
	}
	if termsErr != nil {
		validation = "invalid membership order terms"
	}
	if termsErr == nil && terms.VerificationVersion > 0 {
		if tierID := event.GetObjectValue("metadata", "membership_tier_id"); tierID == "" || tierID != terms.Tier.ID {
			validation = "membership tier metadata mismatch"
		}
		if releaseID := event.GetObjectValue("metadata", "membership_release_id"); releaseID == "" || releaseID != strconv.FormatInt(terms.ReleaseID, 10) {
			validation = "membership release metadata mismatch"
		}
		liveMode := strings.ToLower(strings.TrimSpace(event.GetObjectValue("livemode")))
		if liveMode != "true" && liveMode != "false" {
			validation = "Stripe environment is missing"
		} else {
			actualEnvironment := "test"
			if liveMode == "true" {
				actualEnvironment = "prod"
			}
			if terms.ProviderEnvironment == "" || terms.ProviderEnvironment != actualEnvironment {
				validation = "Stripe environment mismatch"
			}
		}
	}
	receipt := event.GetObjectValue("payment_intent")
	if receipt == "" {
		receipt = event.GetObjectValue("id")
	}
	_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{
		TradeNo: tradeNo, Provider: model.PaymentProviderStripe, ReceiptID: receipt, AmountMinor: amount, Currency: strings.ToUpper(event.GetObjectValue("currency")),
		OneTime: event.GetObjectValue("mode") == string(stripe.CheckoutSessionModePayment), Paid: event.GetObjectValue("payment_status") == "paid", ValidationError: validation,
	})
	return err
}

func completeMembershipCreem(event *CreemWebhookEvent) error {
	if event == nil {
		return model.ErrMembershipInvalidInput
	}
	order, err := model.GetMembershipOrder(event.Object.RequestId, 0)
	if err != nil {
		return err
	}
	var terms model.MembershipOrderTerms
	termsErr := common.UnmarshalJsonStr(order.Terms, &terms)
	validation := ""
	if termsErr != nil {
		validation = "invalid membership order terms"
	}
	expectedProduct := ""
	if termsErr == nil {
		expectedProduct = strings.TrimSpace(terms.ProviderProductID)
		if expectedProduct == "" {
			// Legacy orders predate the provider snapshot. The published tier is
			// the only compatible fallback for those orders.
			expectedProduct = strings.TrimSpace(terms.Tier.PaymentProducts[model.PaymentProviderCreem])
		}
	}
	if expectedProduct == "" {
		validation = "Creem product identity is unavailable"
	} else if event.Object.Product.Id != expectedProduct || event.Object.Order.Product != expectedProduct {
		validation = "Creem product mismatch"
	}
	if event.Object.Product.BillingType != "onetime" || event.Object.Order.Type != "onetime" || event.Object.Units != 1 {
		validation = "Creem payment is not a one-time unit"
	}
	if termsErr == nil && terms.VerificationVersion > 0 {
		expectedEnvironment := strings.TrimSpace(terms.ProviderEnvironment)
		if expectedEnvironment == "" || event.Object.Order.Mode == "" || !strings.EqualFold(event.Object.Order.Mode, expectedEnvironment) {
			validation = "Creem environment mismatch"
		}
		if event.Object.Mode == "" || !strings.EqualFold(event.Object.Mode, expectedEnvironment) {
			validation = "Creem event environment mismatch"
		}
	}
	_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{
		TradeNo: event.Object.RequestId, Provider: model.PaymentProviderCreem, ReceiptID: event.Object.Order.Id,
		AmountMinor: int64(event.Object.Order.AmountPaid), Currency: strings.ToUpper(event.Object.Order.Currency),
		OneTime: event.Object.Order.Type == "onetime" && event.Object.Product.BillingType == "onetime" && event.Object.Units == 1, Paid: event.Object.Order.Status == "paid", ValidationError: validation,
	})
	return err
}

func completeMembershipPancake(event *service.WaffoPancakeWebhookEvent) error {
	if event == nil {
		return model.ErrMembershipInvalidInput
	}
	order, err := model.GetMembershipOrder(event.Data.OrderMerchantExternalID, 0)
	if err != nil {
		return err
	}
	var terms model.MembershipOrderTerms
	termsErr := common.UnmarshalJsonStr(order.Terms, &terms)
	validation := ""
	if termsErr != nil {
		validation = "invalid membership order terms"
	}
	if event.Data.MerchantProvidedBuyerIdentity != service.WaffoPancakeBuyerIdentityFromUserID(order.UserID) {
		validation = "buyer identity mismatch"
	}
	expectedStore := strings.TrimSpace(setting.WaffoPancakeStoreID)
	if termsErr == nil && terms.ProviderStoreID != "" {
		expectedStore = strings.TrimSpace(terms.ProviderStoreID)
	}
	if expectedStore == "" || event.StoreID != expectedStore {
		validation = "store identity mismatch"
	}
	if termsErr == nil && terms.VerificationVersion > 0 {
		if terms.ProviderEnvironment == "" || event.Mode == "" || !strings.EqualFold(event.Mode, terms.ProviderEnvironment) {
			validation = "Pancake environment mismatch"
		}
		productID := strings.TrimSpace(terms.ProviderProductID)
		if productID == "" {
			validation = "Pancake product identity is unavailable"
		} else {
			metadataProductID := event.Data.OrderMetadata["membership_product_id"]
			if metadataProductID == "" {
				metadataProductID = event.Data.ProductMetadata["membership_product_id"]
			}
			metadataTierID := event.Data.OrderMetadata["membership_tier_id"]
			if metadataTierID == "" {
				metadataTierID = event.Data.ProductMetadata["membership_tier_id"]
			}
			metadataReleaseID := event.Data.OrderMetadata["membership_release_id"]
			if metadataReleaseID == "" {
				metadataReleaseID = event.Data.ProductMetadata["membership_release_id"]
			}
			if metadataProductID != productID || metadataTierID != terms.Tier.ID || metadataReleaseID != strconv.FormatInt(terms.ReleaseID, 10) {
				validation = "Pancake product metadata mismatch"
			}
		}
	}
	amount, err := membershipMoneyMinor(event.Data.Amount)
	if err != nil {
		validation = "invalid provider amount"
	}
	_, err = model.CompleteMembershipPayment(model.MembershipPaymentInput{
		TradeNo: order.TradeNo, Provider: model.PaymentProviderWaffoPancake, ReceiptID: event.Data.OrderID, AmountMinor: amount, Currency: strings.ToUpper(event.Data.Currency),
		OneTime: true, Paid: event.NormalizedEventType() == "order.completed", ValidationError: validation,
	})
	return err
}

// Membership callbacks remain available when sales are paused. Authenticated
// provider facts, including late payments, must still reach the durable ledger.
func membershipCallbackConfigured(provider string) bool {
	switch provider {
	case model.PaymentProviderStripe:
		return setting.StripeWebhookSecret != "" && setting.StripeApiSecret != ""
	case model.PaymentProviderCreem:
		return setting.CreemWebhookSecret != "" && setting.CreemApiKey != ""
	case model.PaymentProviderWaffoPancake:
		return setting.WaffoPancakeMerchantID != "" && setting.WaffoPancakePrivateKey != ""
	default:
		return false
	}
}

func handleMembershipStripeEvent(event stripe.Event) error {
	tradeNo := event.GetObjectValue("client_reference_id")
	switch event.Type {
	case stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		if event.GetObjectValue("payment_status") != "paid" {
			return nil
		}
		return completeMembershipStripe(event)
	case stripe.EventTypeCheckoutSessionExpired, stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
		order, err := model.GetMembershipOrder(tradeNo, 0)
		if err != nil {
			return err
		}
		if order.Provider != model.PaymentProviderStripe {
			return model.ErrPaymentMethodMismatch
		}
		_, err = model.CloseMembershipOrder(tradeNo, 0)
		return err
	default:
		return nil
	}
}

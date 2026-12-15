package service

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// EpayRSAKeys lives only inside encrypted payment snapshots. Nil means the
// original MD5 protocol. Merchant order queries keep using the frozen API key.
type EpayRSAKeys struct {
	MerchantPrivateKey string
	PlatformPublicKey  string
}

func CurrentEpayRSAKeys() *EpayRSAKeys {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	setting := operation_setting.GetPaymentSetting()
	if setting.EpaySignType != operation_setting.EpaySignTypeRSA {
		return nil
	}
	return &EpayRSAKeys{MerchantPrivateKey: setting.EpayMerchantPrivateKey, PlatformPublicKey: setting.EpayPlatformPublicKey}
}

func (keys *EpayRSAKeys) Client(address, merchantID, key string) (*epay.Client, error) {
	if strings.TrimSpace(address) == "" || strings.TrimSpace(merchantID) == "" {
		return nil, errors.New("Epay merchant is not configured")
	}
	config := &epay.Config{PartnerID: merchantID, Key: key}
	if keys != nil {
		config.SignType = epay.SignTypeRSA
		config.MerchantPrivateKey = keys.MerchantPrivateKey
		config.PlatformPublicKey = keys.PlatformPublicKey
	} else if strings.TrimSpace(key) == "" {
		return nil, errors.New("Epay key is not configured")
	}
	return epay.NewClient(config, address)
}

func GetCallbackAddress() string {
	if operation_setting.CustomCallbackAddress == "" {
		return system_setting.ServerAddress
	}
	return operation_setting.CustomCallbackAddress
}

// MembershipNotifyURL only changes machine notifications. Browser return URLs
// and already persisted checkout forms retain their original destinations.
func MembershipNotifyURL() (*url.URL, error) {
	base := strings.TrimSpace(os.Getenv("KKAI_MEMBERSHIP_NOTIFY_ADDRESS"))
	if base == "" {
		base = GetCallbackAddress()
	}
	address, err := url.Parse(base)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil || address.RawQuery != "" || address.Fragment != "" || strings.Trim(address.Path, "/") != "" {
		return nil, errors.New("membership notification address must be an HTTPS origin")
	}
	address.Path = "/api/membership/epay/notify"
	return address, nil
}

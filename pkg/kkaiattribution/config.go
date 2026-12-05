package kkaiattribution

import (
	"io"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	OriginsEnvironmentVariable              = "KKAI_ATTRIBUTION_ORIGINS"
	SecretEnvironmentVariable               = "KKAI_ATTRIBUTION_SECRET"
	Sub2ResponsesOriginsEnvironmentVariable = "KKAI_SUB2_RESPONSES_ORIGINS"
	ConfigFileEnvironmentVariable           = "KKAI_ATTRIBUTION_CONFIG_FILE"
	defaultConfigFile                       = "/data/kkai-attribution.json"
	maxConfigFileSize                       = 16 * 1024
)

func NewSignerFromEnvironment() (*Signer, error) {
	originsRaw := strings.TrimSpace(os.Getenv(OriginsEnvironmentVariable))
	secret := os.Getenv(SecretEnvironmentVariable)
	if originsRaw == "" && secret == "" && strings.TrimSpace(os.Getenv(Sub2ResponsesOriginsEnvironmentVariable)) == "" {
		return newSignerFromConfigFile()
	}
	if originsRaw == "" || secret == "" {
		return nil, ErrInvalidConfiguration
	}
	return newConfiguredSigner(splitOrigins(originsRaw), secret, splitOrigins(os.Getenv(Sub2ResponsesOriginsEnvironmentVariable)))
}

func splitOrigins(raw string) []string {
	var entries []string
	for _, part := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(part); value != "" {
			entries = append(entries, value)
		}
	}
	return entries
}

func newConfiguredSigner(origins []string, secret string, sub2Origins []string) (*Signer, error) {
	signer, err := NewSigner(origins, secret)
	if err != nil || len(sub2Origins) == 0 {
		return signer, err
	}
	trusted, err := newOriginSet(sub2Origins)
	if err != nil {
		return nil, err
	}
	for origin := range trusted {
		if _, signed := signer.origins[origin]; !signed {
			return nil, ErrInvalidConfiguration
		}
	}
	signer.sub2ResponsesOrigins = trusted
	return signer, nil
}

func newSignerFromConfigFile() (*Signer, error) {
	path := strings.TrimSpace(os.Getenv(ConfigFileEnvironmentVariable))
	usingDefault := path == ""
	if usingDefault {
		path = defaultConfigFile
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && usingDefault {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrInvalidConfiguration
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrInvalidConfiguration
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) || !openedInfo.Mode().IsRegular() || openedInfo.Mode().Perm()&0077 != 0 || openedInfo.Size() > maxConfigFileSize {
		return nil, ErrInvalidConfiguration
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConfigFileSize+1))
	if err != nil || len(data) > maxConfigFileSize {
		return nil, ErrInvalidConfiguration
	}
	var config struct {
		Origins              []string `json:"origins"`
		Sub2ResponsesOrigins []string `json:"sub2_responses_origins"`
		Secret               string   `json:"secret"`
	}
	if common.Unmarshal(data, &config) != nil {
		return nil, ErrInvalidConfiguration
	}
	return newConfiguredSigner(config.Origins, config.Secret, config.Sub2ResponsesOrigins)
}

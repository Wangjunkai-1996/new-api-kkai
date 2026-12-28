package qualitynotice

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/mail"
	"strings"
)

// The reviewed launch copy is embedded. Admin requests cannot supply links,
// content, a destination address or a different campaign ID.
//
//go:embed templates/email.html
var launchHTML string

//go:embed templates/email.txt
var launchText string

const LaunchID = "kkai-gpt-quality-guarantee-v1"
const UnsubscribePath = "/api/quality/unsubscribe"

func LaunchDraft() Draft {
	return Draft{Campaign: LaunchID, Origin: "https://api.kkai.win", Subject: "KKAI 小站｜测出 GPT 降智，这段额度我们退", HTML: launchHTML, Text: launchText}
}

func LaunchMessage(token string) (Message, error) {
	d := LaunchDraft()
	if err := d.validate(); err != nil {
		return Message{}, err
	}
	if len(token) != 64 {
		return Message{}, ErrDraft
	}
	if _, err := hex.DecodeString(token); err != nil {
		return Message{}, ErrDraft
	}
	return d.render(d.Origin + UnsubscribePath + "#" + token)
}

func Fingerprint(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func NormalizeAddress(raw string) string {
	address := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address || parsed.Name != "" || strings.ContainsAny(address, ";\r\n") {
		return ""
	}
	return address
}

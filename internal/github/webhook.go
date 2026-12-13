package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const MaxWebhookBytes = 5 << 20

func Verify(secret, signature string, body []byte) bool {
	if secret == "" || !strings.HasPrefix(signature, "sha256=") || len(signature) != 7+sha256.Size*2 {
		return false
	}
	sig, err := hex.DecodeString(signature[7:])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

type Event struct {
	Action     string     `json:"action"`
	Repository Repository `json:"repository"`
	Ref        string     `json:"ref"`
	Created    bool       `json:"created"`
	Deleted    bool       `json:"deleted"`
	Forced     bool       `json:"forced"`
	Release    struct {
		ID int64 `json:"id"`
	} `json:"release"`
	Commits []Changes `json:"commits"`
}

type Changes struct {
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
}

func (e Event) BranchMatches(configured string) bool {
	if configured == "" {
		configured = e.Repository.DefaultBranch
	}
	return configured != "" && !e.Deleted && e.Ref == "refs/heads/"+configured
}

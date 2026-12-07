package urlsanitize

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzSanitizeURLForLog(f *testing.F) {
	f.Add("alice", "s3cr3tPass", "token", "tok12345", "limit", "20", false)
	f.Add("user", "pw!@#", "X-Amz-Signature", "sig99999", "cursor", "abc", true)
	f.Add("", "", "API_KEY", "key77777", "filter", "ios", false)
	f.Add("bot", "tok", "policy", "pol88888", "page", "2", true)

	f.Fuzz(func(t *testing.T, user, pass, sensKey, sensVal, benignKey, benignVal string, includeSigned bool) {
		if sensVal == "" {
			sensVal = "secretval"
		}
		if pass == "" {
			pass = "secretpass"
		}

		q := make(url.Values)
		cleanSensKey := "token"
		if _, ok := DefaultSensitiveQueryKeys[strings.ToLower(sensKey)]; ok {
			cleanSensKey = sensKey
		}
		q.Set(cleanSensKey, sensVal)

		cleanBenignKey := "page"
		if benignKey != "" &&
			!isSensitiveQueryKey(benignKey, DefaultSensitiveQueryKeys) &&
			!isSensitiveQueryKey(benignKey, DefaultSignedQueryKeys) &&
			!strings.ContainsAny(benignKey, "&=;#") {
			cleanBenignKey = benignKey
		}
		if benignVal == "" || strings.ContainsAny(benignVal, "&=;#") {
			benignVal = "42"
		}
		q.Set(cleanBenignKey, benignVal)

		if includeSigned {
			q.Set("X-Amz-Signature", "signedval999")
		}

		u := &url.URL{
			Scheme:   "https",
			User:     url.UserPassword(user, pass),
			Host:     "api.appstoreconnect.apple.com",
			Path:     "/v1/apps",
			RawQuery: q.Encode(),
		}
		raw := u.String()

		out := SanitizeURLForLog(raw, DefaultSignedQueryKeys, DefaultSensitiveQueryKeys)
		out2 := SanitizeURLForLog(out, DefaultSignedQueryKeys, DefaultSensitiveQueryKeys)
		if out != out2 {
			t.Fatalf("SanitizeURLForLog not idempotent:\nfirst:  %q\nsecond: %q", out, out2)
		}

		parsed, err := url.Parse(out)
		if err != nil {
			t.Fatalf("SanitizeURLForLog produced unparseable URL %q: %v", out, err)
		}
		if parsed.User != nil {
			if _, hasPass := parsed.User.Password(); hasPass {
				t.Fatalf("userinfo password survived redaction in %q", out)
			}
			if parsed.User.Username() != "[REDACTED]" {
				t.Fatalf("userinfo username = %q, want [REDACTED]", parsed.User.Username())
			}
		}

		outQuery := parsed.Query()
		if got := outQuery.Get(cleanSensKey); got != "[REDACTED]" {
			t.Fatalf("sensitive param %q = %q, want [REDACTED] (raw=%q out=%q)", cleanSensKey, got, raw, out)
		}
		if HasSignedQuery(q, DefaultSignedQueryKeys) {
			for k, vals := range outQuery {
				for _, v := range vals {
					if v != "[REDACTED]" {
						t.Fatalf("signed URL leaked param %q=%q in %q", k, v, out)
					}
				}
			}
		} else if !strings.EqualFold(cleanBenignKey, cleanSensKey) {
			if got := outQuery.Get(cleanBenignKey); got != benignVal {
				t.Fatalf("benign param %q = %q, want %q on unsigned URL %q", cleanBenignKey, got, benignVal, out)
			}
		}
	})
}

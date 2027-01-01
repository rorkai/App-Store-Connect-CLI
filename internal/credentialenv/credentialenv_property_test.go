package credentialenv

import (
	"strings"
	"testing"
)

func FuzzIsSensitive(f *testing.F) {
	f.Add("ASC_KEY_ID")
	f.Add("asc_private_key_b64")
	f.Add("  ASC_WEB_SESSION \n")
	f.Add("PATH")
	f.Add("ASC_OUTPUT")
	f.Add("ASC_S3_SECRET_ACCESS_KEY")
	f.Add("CLOUDKIT_MANAGEMENT_TOKEN")

	f.Fuzz(func(t *testing.T, input string) {
		got := IsSensitive(input)
		if IsSensitive(strings.ToLower(input)) != got {
			t.Fatalf("IsSensitive(%q) = %v, differs from lowercase", input, got)
		}
		if IsSensitive(strings.ToUpper(input)) != got {
			t.Fatalf("IsSensitive(%q) = %v, differs from uppercase", input, got)
		}
		if IsSensitive(" \t"+input+"\r\n ") != got {
			t.Fatalf("IsSensitive(%q) = %v, differs when whitespace-padded", input, got)
		}
	})
}

func TestIsSensitiveDistinguishesCredentialsFromOperatorEnv(t *testing.T) {
	t.Parallel()

	sensitive := []string{
		"ASC_KEY_ID", "asc_issuer_id", "ASC_PRIVATE_KEY_B64", "ASC_BEARER_TOKEN",
		"ASC_WEB_SESSION", "ASC_STOREKIT_PRIVATE_KEY", "ASC_ADS_CLIENT_SECRET",
		"ASC_S3_SECRET_ACCESS_KEY", "CLOUDKIT_MANAGEMENT_TOKEN", "ASC_SLACK_WEBHOOK",
		"ASC_DEMO_ACCOUNT_PASSWORD", "ASC_NOTIFY_WEBHOOK", "ASC_WORKFLOW_KEY_ID",
	}
	for _, key := range sensitive {
		if !IsSensitive(key) {
			t.Fatalf("IsSensitive(%q) = false, want true", key)
		}
	}

	benign := []string{
		"PATH", "HOME", "TMPDIR", "USER", "SHELL",
		"ASC_OUTPUT", "ASC_PROFILE", "ASC_APP_ID", "ASC_TIMEOUT",
		"ASC_RETRY_LOG", "ASC_DEBUG", "ASC_CONFIG_PATH", "ASC_WEBHOOK_SECRET",
	}
	for _, key := range benign {
		if IsSensitive(key) || IsSensitive(strings.ToLower(key)) {
			t.Fatalf("IsSensitive(%q) = true, want false", key)
		}
	}
}

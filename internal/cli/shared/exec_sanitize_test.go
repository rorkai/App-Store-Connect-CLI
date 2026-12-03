package shared

import (
	"slices"
	"testing"
)

func TestFilterExecEnvironmentStripsCredentials(t *testing.T) {
	got := filterExecEnvironment([]string{
		"PATH=/usr/bin",
		"ASC_APP_ID=123",
		"ASC_WEB_PASSWORD=apple-id-password",
		"ASC_WEB_SECURITY_KEY_PIN=1234",
		"ASC_PRIVATE_KEY_B64=cGVt",
		"ASC_STOREKIT_PRIVATE_KEY=sk",
		"ASC_CLOUDKIT_MANAGEMENT_TOKEN=ck-mgmt",
		"ASC_CLOUDKIT_PRIVATE_KEY=ck-key",
		"CLOUDKIT_MANAGEMENT_TOKEN=ck-mgmt-direct",
		"CLOUDKIT_USER_TOKEN=ck-user-direct",
		"ASC_S3_SECRET_ACCESS_KEY=s3",
		"ASC_DEMO_ACCOUNT_PASSWORD=demo",
		"ASC_SLACK_WEBHOOK=https://hooks.slack.com/services/T/B/x",
		"HOOK_SECRET=hmac",
	}, false, "HOOK_SECRET")
	want := []string{"PATH=/usr/bin", "ASC_APP_ID=123"}
	if !slices.Equal(got, want) {
		t.Fatalf("filterExecEnvironment() = %v, want %v", got, want)
	}
}

package shared

import (
	"strings"
	"testing"
)

func TestNormalizeAppStoreVersionStatesAcceptsReadyForDistribution(t *testing.T) {
	states, err := NormalizeAppStoreVersionStates([]string{"READY_FOR_DISTRIBUTION"})
	if err != nil {
		t.Fatalf("NormalizeAppStoreVersionStates() error = %v", err)
	}
	if len(states) != 1 || states[0] != "READY_FOR_DISTRIBUTION" {
		t.Fatalf("NormalizeAppStoreVersionStates() = %#v, want READY_FOR_DISTRIBUTION", states)
	}
}

func TestAppStoreVersionStateListMentionsReadyForDistribution(t *testing.T) {
	_, err := NormalizeAppStoreVersionStates([]string{"NOPE"})
	if err == nil {
		t.Fatal("expected unsupported state error, got nil")
	}
	if !strings.Contains(err.Error(), "READY_FOR_DISTRIBUTION") {
		t.Fatalf("expected error to mention READY_FOR_DISTRIBUTION, got %q", err.Error())
	}
}

func TestValidateAppStoreVersionStateFilterCombinationRejectsMixedFilterOnlyStates(t *testing.T) {
	err := ValidateAppStoreVersionStateFilterCombination([]string{"READY_FOR_SALE", "READY_FOR_DISTRIBUTION"})
	if err == nil {
		t.Fatal("expected mixed filter-only states to be rejected")
	}
	if !strings.Contains(err.Error(), "READY_FOR_SALE") {
		t.Fatalf("expected error to mention appStoreState-only state, got %q", err.Error())
	}
}

func TestValidateAppStoreVersionStateFilterCombinationAllowsCompatibleVersionStates(t *testing.T) {
	if err := ValidateAppStoreVersionStateFilterCombination([]string{"READY_FOR_REVIEW", "READY_FOR_DISTRIBUTION"}); err != nil {
		t.Fatalf("ValidateAppStoreVersionStateFilterCombination() error = %v", err)
	}
}

func TestPlatformFlagsAcceptAppleOSNames(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "macOS", want: "MAC_OS"},
		{value: "tvos", want: "TV_OS"},
		{value: " visionOS ", want: "VISION_OS"},
		{value: "mac_os", want: "MAC_OS"},
		{value: "iOS", want: "IOS"},
	} {
		got, err := NormalizeAppStoreVersionPlatform(test.value)
		if err != nil || got != test.want {
			t.Fatalf("NormalizeAppStoreVersionPlatform(%q) = %q, %v; want %q", test.value, got, err, test.want)
		}
		platform, err := NormalizePlatform("--platform", test.value)
		if err != nil || string(platform) != test.want {
			t.Fatalf("NormalizePlatform(%q) = %q, %v; want %q", test.value, platform, err, test.want)
		}
		platforms, err := NormalizeAppStoreVersionPlatforms(SplitCSVUpper("IOS," + test.value))
		if err != nil || strings.Join(platforms, ",") != "IOS,"+test.want {
			t.Fatalf("NormalizeAppStoreVersionPlatforms(%q) = %v, %v; want [IOS %s]", test.value, platforms, err, test.want)
		}
	}
	if _, err := NormalizeAppStoreVersionPlatform("watchOS"); err == nil || !strings.Contains(err.Error(), "IOS, MAC_OS, TV_OS, VISION_OS") {
		t.Fatalf("NormalizeAppStoreVersionPlatform(watchOS) error = %v, want the accepted platforms", err)
	}
}

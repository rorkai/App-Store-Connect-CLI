package cmdtest

import (
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func TestValidateIPAReportsOnDemandResources(t *testing.T) {
	const id = "build.on_demand_resources"
	fixture := withIPadScreenshots(validateIPadFixture())

	ipa := writeValidateIPA(t, validateIPAInfo([]int{1}), "Payload/Demo.app/OnDemandResources.plist")
	report, err := runValidateIPadReport(t, fixture, "--ipa", ipa, "--strict")
	if err != nil {
		t.Fatalf("an informational finding must not block --strict: %v", err)
	}
	check, ok := findValidateCheck(report.Checks, id)
	if !ok || check.Severity != validation.SeverityInfo {
		t.Fatalf("%s = %+v (found %v), want an info check", id, check, ok)
	}

	// A framework's own file does not mean the app declares On-Demand Resources.
	ipa = writeValidateIPA(t, validateIPAInfo([]int{1}), "Payload/Demo.app/Frameworks/Kit.framework/OnDemandResources.plist")
	report, err = runValidateIPadReport(t, fixture, "--ipa", ipa)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if hasCheckWithID(report.Checks, id) {
		t.Fatalf("unexpected %s in %+v", id, report.Checks)
	}
}

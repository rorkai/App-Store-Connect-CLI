package validation

// onDemandResourcesChecks reports a binary that contains On-Demand Resources.
//
// Apple announced on November 12, 2026 that starting in early 2027 it refuses
// such uploads from new apps and from apps that have never used the feature:
// https://developer.apple.com/help/app-store-connect/release-notes/.
// The App Store Connect API does not report whether an app has used it before,
// so the finding never blocks.
func onDemandResourcesChecks(present bool) []CheckResult {
	if !present {
		return nil
	}
	return []CheckResult{{
		ID:           "build.on_demand_resources",
		Severity:     SeverityInfo,
		ResourceType: "build",
		Message:      "the IPA contains On-Demand Resources; starting in early 2027, App Store Connect does not accept them in uploads from new apps or apps that have never used the feature",
		Remediation:  "If this app has never shipped On-Demand Resources, move them to Background Assets, which Apple recommends, or into the app bundle",
	}}
}

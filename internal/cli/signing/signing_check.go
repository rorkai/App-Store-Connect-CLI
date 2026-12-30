package signing

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"flag"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/artifacts"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	signingCheckKindIdentity = "identity"
	signingCheckKindProfile  = "profile"
)

const signingCheckStatesHelp = `state is the first problem found, and detail names every one:
  ok                    works
  expiring              expires within --minimum-validity-days
  expired               the certificate or profile expired
  invalid               App Store Connect marks the profile INVALID, or the certificate is not valid yet
  not-found             App Store Connect does not list it, for example because it was revoked or deleted
  certificate-mismatch  the profile does not embed the certificate`

const signingCheckLimitsHelp = `App Store Connect does not say why a profile is invalid or a certificate is
missing. The check does not compare the profile with the entitlements of the app
or with the registered devices. notChecked in the output lists these limits and
every file whose state at Apple is unknown. If the files and the API key belong
to different teams, the command fails and names both teams. --offline sends no
request and checks only dates and whether the files match.

Any state but ok exits 1 after the report. fixCommands holds commands that
create a replacement. None of them deletes or revokes anything.`

func newSigningCheckCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("check", flag.ExitOnError)

	identityPath := fs.String("identity", "", "Protected PKCS#12 signing identity file")
	identityPasswordFile := fs.String("identity-password-file", "", "Protected 0600 file containing the PKCS#12 password")
	identitySHA256 := fs.String("identity-sha256", "", "SHA-256 certificate fingerprint selecting one identity of the PKCS#12 file")
	profilePath := fs.String("provisioning-profile", "", "Provisioning profile file")
	bundleID := fs.String("bundle-id", "", "Also check that --provisioning-profile covers this bundle identifier")
	minimumValidityDays := fs.Int("minimum-validity-days", 0, "Report files that expire within this many days as expiring")
	offline := fs.Bool("offline", false, "Send no request; check only the files")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "check",
		ShortUsage: "asc signing check [--identity PATH] [--provisioning-profile PATH] [flags]",
		ShortHelp:  "Check whether a signing identity and a provisioning profile still work.",
		LongHelp: `Check whether a signing identity and a provisioning profile still work, without
changing anything. The files are read into memory; nothing is written, and no
keychain is used. Pass --identity, --provisioning-profile, or both.

` + signingCheckStatesHelp + `
  bundle-id-mismatch    the profile does not cover --bundle-id

` + signingCheckLimitsHelp + `

Use asc signing sync check for a whole signing sync store.

Examples:
  asc signing check --identity ./signing/App.p12 --identity-password-file ./secrets/p12-password --provisioning-profile ./signing/App.mobileprovision
  asc signing check --provisioning-profile ./signing/App.mobileprovision --bundle-id com.example.app
  asc signing check --identity ./signing/App.p12 --identity-password-file ./secrets/p12-password --minimum-validity-days 30
  asc signing check --provisioning-profile ./signing/App.mobileprovision --offline`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			if err := d.RejectBlankFlags(fs, "identity", "identity-password-file", "identity-sha256", "provisioning-profile", "bundle-id"); err != nil {
				return err
			}
			if *identityPath == "" && *profilePath == "" {
				return d.MissingUsageError("--identity or --provisioning-profile is required")
			}
			if *identityPath == "" && (*identityPasswordFile != "" || *identitySHA256 != "") {
				return d.UsageError("--identity-password-file and --identity-sha256 require --identity")
			}
			if *profilePath == "" && *bundleID != "" {
				return d.UsageError("--bundle-id requires --provisioning-profile")
			}
			if err := validateSigningCheckMinimumValidity(d, *minimumValidityDays); err != nil {
				return err
			}
			if _, err := normalizeCertificateFingerprint(*identitySHA256); err != nil {
				return d.UsageErr(err)
			}

			check := signingCheck{now: d.Now(), bundleID: strings.TrimSpace(*bundleID), minimumValidityDays: *minimumValidityDays, fixProfile: signingCheckFetchCommand}
			if *identityPath != "" {
				var password []byte
				if *identityPasswordFile != "" {
					var err error
					password, err = readNonEmptyIdentityPasswordFile(d, *identityPasswordFile)
					if err != nil {
						return fmt.Errorf("signing check: %w", err)
					}
					defer clear(password)
				}
				identity, err := loadPKCS12Identity(*identityPath, string(password), *identitySHA256)
				if err != nil {
					return fmt.Errorf("signing check: %w", err)
				}
				check.addIdentity(*identityPath, identity.Certificate)
			}
			if *profilePath != "" {
				data, err := readBoundedSigningRunFile(*profilePath, signingRunInputLimit, false)
				if err != nil {
					return classifySigningInputError(signingInputReadError("--provisioning-profile", fmt.Errorf("signing check: read provisioning profile: %w", err)))
				}
				profile, err := parseIdentityMobileProvision(data)
				if err != nil {
					return classifySigningInputError(signingInputDecodeError("--provisioning-profile", fmt.Errorf("signing check: read provisioning profile: %w", err)))
				}
				check.addProfile(*profilePath, "", profile)
			}
			return check.run(ctx, d, "signing check", *offline, asc.SigningCheckResult{}, output)
		},
	}
}

func validateSigningCheckMinimumValidity(d *shared.Deps, days int) error {
	if days < 0 || days > reconcileMaximumValidityDays {
		return d.InvalidUsageErrorf("--minimum-validity-days must be between 0 and %d", reconcileMaximumValidityDays)
	}
	return nil
}

type signingCheckTarget struct {
	asc.SigningCheckTarget
	certificate *x509.Certificate
	profile     *identityMobileProvision
	expires     time.Time
	problems    []string
}

// signingCheck collects the signing files of one run and judges them together.
type signingCheck struct {
	now                 time.Time
	bundleID            string
	minimumValidityDays int
	targets             []*signingCheckTarget
	// certificates are stored without a private key.
	certificates []*x509.Certificate
	gaps         []asc.SigningCheckGap
	// store marks a set of files in which one may replace another.
	store bool
	// fixProfile returns the commands that create a working profile.
	fixProfile func(target *signingCheckTarget, linkedIdentity bool) []string
}

func (check *signingCheck) addIdentity(path string, certificate *x509.Certificate) {
	check.targets = append(check.targets, &signingCheckTarget{
		SigningCheckTarget: asc.SigningCheckTarget{
			Kind:              signingCheckKindIdentity,
			Path:              path,
			Name:              certificate.Subject.CommonName,
			TeamID:            certificateTeamID(certificate),
			CertificateSHA256: signingCertificateSHA256(certificate),
			State:             asc.SigningCheckOK,
			AppleState:        asc.SigningCheckAppleNotChecked,
		},
		certificate: certificate,
	})
}

func (check *signingCheck) addProfile(path, profileType string, profile *identityMobileProvision) {
	target := &signingCheckTarget{
		SigningCheckTarget: asc.SigningCheckTarget{
			Kind:        signingCheckKindProfile,
			Path:        path,
			Name:        profile.Name,
			BundleID:    signingCheckProfileBundleID(profile),
			ProfileType: profileType,
			ProfileUUID: profile.UUID,
			State:       asc.SigningCheckOK,
			AppleState:  asc.SigningCheckAppleNotChecked,
		},
		profile: profile,
	}
	if len(profile.TeamIdentifier) > 0 {
		target.TeamID = strings.TrimSpace(profile.TeamIdentifier[0])
	}
	if target.ProfileType == "" {
		target.ProfileType = inferSigningCheckProfileType(profile)
	}
	check.targets = append(check.targets, target)
}

// signingCheckProfileBundleID returns the identifier a profile covers without
// its prefix. A wildcard identifier keeps its asterisk.
func signingCheckProfileBundleID(profile *identityMobileProvision) string {
	identifier, _ := profile.Entitlements["application-identifier"].(string)
	if identifier == "" {
		identifier, _ = profile.Entitlements["com.apple.application-identifier"].(string)
	}
	for _, prefix := range profile.ApplicationIdentifierPrefix {
		if bundleID, found := strings.CutPrefix(identifier, strings.TrimSpace(prefix)+"."); found {
			return bundleID
		}
	}
	return ""
}

// inferSigningCheckProfileType leaves Mac profiles without a type because their
// contents do not tell a Mac app from Mac Catalyst.
func inferSigningCheckProfileType(profile *identityMobileProvision) string {
	for _, profileType := range []string{
		"IOS_APP_DEVELOPMENT", "IOS_APP_ADHOC", "IOS_APP_INHOUSE", "IOS_APP_STORE",
		"TVOS_APP_DEVELOPMENT", "TVOS_APP_ADHOC", "TVOS_APP_INHOUSE", "TVOS_APP_STORE",
	} {
		if identityProfileTypeMatches(profile, profileType) && signingPullProfilePlatformMatches(profile, profileType) {
			return profileType
		}
	}
	return ""
}

func signingCheckBundleIDCovers(covered, bundleID string) bool {
	if prefix, wildcard := strings.CutSuffix(covered, "*"); wildcard {
		return strings.HasPrefix(bundleID, prefix) && len(bundleID) > len(prefix)
	}
	return covered == bundleID
}

func (target *signingCheckTarget) embeds(fingerprint string) bool {
	return target.profile != nil && profileEmbedsCertificate(target.profile, fingerprint)
}

func (target *signingCheckTarget) problem(state, format string, args ...any) {
	if target.State == asc.SigningCheckOK {
		target.State = state
	}
	target.problems = append(target.problems, fmt.Sprintf(format, args...))
}

// run judges every target, prints the report, and fails when one does not work.
func (check *signingCheck) run(ctx context.Context, d *shared.Deps, command string, offline bool, result asc.SigningCheckResult, output shared.OutputFlags) error {
	if offline {
		check.gaps = append(check.gaps, asc.SigningCheckGap{Reason: "--offline: App Store Connect was not asked, so revoked certificates and invalid or deleted profiles are not reported."})
	}
	check.judgeFiles()
	if !offline {
		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
		if err := check.judgeAtApple(ctx, d, client); err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
	}
	check.judgeExpiring()
	check.markUnused()

	result.Offline = offline
	result.MinimumValidityDays = check.minimumValidityDays
	result.NotChecked = append(check.gaps, asc.SigningCheckGap{Reason: "Entitlements of the app and registered devices are not compared with the profiles."})
	failed := 0
	for _, target := range check.targets {
		target.Detail = strings.Join(target.problems, "; ")
		if target.State != asc.SigningCheckOK && !target.Unused {
			failed++
			target.FixCommands = check.fixCommands(target)
		}
		result.Targets = append(result.Targets, target.SigningCheckTarget)
	}
	result.OK = failed == 0
	if err := d.PrintOutput(&result, *output.Output, *output.Pretty); err != nil {
		return err
	}
	if failed > 0 {
		return shared.NewReportedError(fmt.Errorf("%s: %d of %d signing file(s) need attention", command, failed, len(check.targets)))
	}
	return nil
}

// judgeFiles checks what the files themselves tell.
func (check *signingCheck) judgeFiles() {
	for _, target := range check.targets {
		if target.profile != nil {
			target.expires = target.profile.ExpirationDate
		} else {
			target.expires = target.certificate.NotAfter
		}
		target.ExpirationDate = target.expires.UTC().Format(time.RFC3339)
		target.DaysRemaining = max(0, int(target.expires.Sub(check.now)/(24*time.Hour)))
		switch {
		case !target.expires.After(check.now):
			target.problem(asc.SigningCheckExpired, "expired at %s", target.ExpirationDate)
		case target.certificate != nil && check.now.Before(target.certificate.NotBefore):
			target.problem(asc.SigningCheckInvalid, "not valid before %s", target.certificate.NotBefore.UTC().Format(time.RFC3339))
		}
		if target.profile != nil {
			if check.bundleID != "" && !signingCheckBundleIDCovers(target.BundleID, check.bundleID) {
				target.problem(asc.SigningCheckBundleIDMismatch, "the profile covers %q, not %q", target.BundleID, check.bundleID)
			}
			check.judgeCertificateMatch(target)
		}
	}
}

// judgeExpiring runs last because every other problem matters more.
func (check *signingCheck) judgeExpiring() {
	limit := time.Duration(check.minimumValidityDays) * 24 * time.Hour
	for _, target := range check.targets {
		if target.State == asc.SigningCheckOK && target.expires.Before(check.now.Add(limit)) {
			target.problem(asc.SigningCheckExpiring, "expires in %d day(s), sooner than the %d required", target.DaysRemaining, check.minimumValidityDays)
		}
	}
}

func (check *signingCheck) judgeCertificateMatch(target *signingCheckTarget) {
	stored := slices.Clone(check.certificates)
	for _, other := range check.targets {
		if other.certificate != nil {
			stored = append(stored, other.certificate)
		}
	}
	if len(stored) == 0 && !check.store {
		return
	}
	embedded, valid := false, false
	for _, certificate := range stored {
		if target.embeds(signingCertificateSHA256(certificate)) {
			embedded = true
			valid = valid || certificate.NotAfter.After(check.now)
		}
	}
	switch {
	case !embedded && check.store:
		target.problem(asc.SigningCheckCertificateMismatch, "the profile embeds none of the stored certificates")
	case !embedded:
		target.problem(asc.SigningCheckCertificateMismatch, "the profile does not embed the certificate of --identity")
	case !valid && check.store:
		target.problem(asc.SigningCheckExpired, "every stored certificate that the profile embeds expired")
	}
}

// judgeAtApple reads the profiles and, unless every target is already
// accounted for, the certificates of the team.
func (check *signingCheck) judgeAtApple(ctx context.Context, d *shared.Deps, client *asc.Client) error {
	needCertificates := false
	matched := make(map[*signingCheckTarget]bool)
	names := make(map[string]string)
	if slices.ContainsFunc(check.targets, func(target *signingCheckTarget) bool { return target.profile != nil }) {
		profiles, err := listSigningCheckProfiles(ctx, d, client)
		if err != nil {
			return fmt.Errorf("list profiles: %w", err)
		}
		byUUID := make(map[string]asc.Resource[asc.ProfileAttributes], len(profiles))
		for _, profile := range profiles {
			byUUID[strings.ToLower(strings.TrimSpace(profile.Attributes.UUID))] = profile
			names[profile.Attributes.Name] = profile.ID
		}
		for _, target := range check.targets {
			if target.profile == nil {
				continue
			}
			profile, found := byUUID[strings.ToLower(strings.TrimSpace(target.ProfileUUID))]
			if !found || target.ProfileUUID == "" {
				needCertificates = true
				continue
			}
			matched[target] = true
			target.AppleID = profile.ID
			if profile.Attributes.ProfileType != "" {
				target.ProfileType = profile.Attributes.ProfileType
			}
			target.AppleState = asc.SigningCheckAppleActive
			if profile.Attributes.ProfileState == asc.ProfileStateInvalid {
				target.AppleState = asc.SigningCheckAppleInvalid
				target.problem(asc.SigningCheckInvalid, "App Store Connect reports the profile as INVALID; a changed App ID capability or a revoked certificate can cause this")
			}
		}
	}
	for _, target := range check.targets {
		needCertificates = needCertificates || target.certificate != nil
	}
	if !needCertificates {
		return nil
	}

	certificates, err := listSigningCheckCertificates(ctx, d, client)
	if err != nil {
		return fmt.Errorf("list certificates: %w", err)
	}
	byFingerprint := make(map[string]asc.Resource[asc.CertificateAttributes], len(certificates))
	teams := make(map[string]struct{})
	for _, certificate := range certificates {
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(certificate.Attributes.CertificateContent))
		if err != nil {
			continue
		}
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		byFingerprint[signingCertificateSHA256(parsed)] = certificate
		if team := certificateTeamID(parsed); team != "" && isSigningCheckTeamCertificate(certificate.Attributes.CertificateType) {
			teams[strings.ToUpper(team)] = struct{}{}
		}
	}
	for _, target := range check.targets {
		if target.certificate == nil {
			continue
		}
		certificate, found := byFingerprint[target.CertificateSHA256]
		if !found {
			continue
		}
		matched[target] = true
		target.AppleID = certificate.ID
		target.AppleState = asc.SigningCheckAppleActive
		if activated := certificate.Attributes.Activated; activated != nil && !*activated {
			// A deactivated certificate keeps working in existing profiles.
			target.AppleState = asc.SigningCheckAppleInactive
			target.problems = append(target.problems, "the certificate is deactivated, so no new profile can use it")
		}
	}
	return check.judgeMissing(matched, names, teams)
}

// judgeMissing reports the targets App Store Connect did not list. Files of a
// team the API key does not belong to say nothing about their state.
func (check *signingCheck) judgeMissing(matched map[*signingCheckTarget]bool, names map[string]string, teams map[string]struct{}) error {
	keyTeams := strings.Join(sortedSigningCheckKeys(teams), ", ")
	otherTeam := func(target *signingCheckTarget) bool {
		_, same := teams[strings.ToUpper(target.TeamID)]
		return len(teams) > 0 && target.TeamID != "" && !same
	}
	fileTeams := make(map[string]struct{})
	for _, target := range check.targets {
		if !otherTeam(target) || matched[target] {
			fileTeams = nil
			break
		}
		fileTeams[target.TeamID] = struct{}{}
	}
	if len(fileTeams) > 0 {
		return fmt.Errorf("the signing files belong to team %s, but the API key belongs to team %s, so App Store Connect cannot tell whether they work; use an API key of team %s, or --offline to check only the files",
			strings.Join(sortedSigningCheckKeys(fileTeams), ", "), keyTeams, strings.Join(sortedSigningCheckKeys(fileTeams), ", "))
	}
	teamUnknown := false
	for _, target := range check.targets {
		if matched[target] {
			continue
		}
		unknown := func(reason string) {
			check.gaps = append(check.gaps, asc.SigningCheckGap{Path: target.Path, Reason: reason})
		}
		if otherTeam(target) {
			unknown(fmt.Sprintf("The file belongs to team %s, but the API key belongs to team %s.", target.TeamID, keyTeams))
			continue
		}
		if target.certificate != nil {
			if kind, err := artifacts.InstallerCertificateType(target.certificate); err == nil && kind == "Developer ID Installer" {
				unknown("The App Store Connect API does not list Developer ID Installer certificates.")
				continue
			}
		}
		if target.profile != nil && target.profile.IsXcodeManaged {
			unknown("Xcode manages this profile and App Store Connect does not list it, so its state at Apple is unknown.")
			continue
		}
		teamUnknown = teamUnknown || len(teams) == 0
		target.AppleState = asc.SigningCheckAppleNotFound
		switch {
		case target.certificate != nil:
			target.problem(asc.SigningCheckNotFound, "App Store Connect does not list the certificate; it may have been revoked")
		case names[target.Name] != "":
			target.problem(asc.SigningCheckNotFound, "App Store Connect does not list this profile; profile %s has the same name but a different UUID", names[target.Name])
		default:
			target.problem(asc.SigningCheckNotFound, "App Store Connect does not list this profile")
		}
	}
	if teamUnknown {
		check.gaps = append(check.gaps, asc.SigningCheckGap{Reason: "The API key lists no signing certificate, so its team could not be compared with the team of the files."})
	}
	return nil
}

// markUnused finds stored files that a working one replaces: a profile whose
// bundle ID and type another working profile covers, and an identity that no
// remaining profile embeds.
func (check *signingCheck) markUnused() {
	if !check.store {
		return
	}
	linked := func(target *signingCheckTarget) bool { return check.linkedIdentity(target) }
	for _, target := range check.targets {
		if target.profile == nil || target.State == asc.SigningCheckOK {
			continue
		}
		target.Unused = slices.ContainsFunc(check.targets, func(other *signingCheckTarget) bool {
			return other.profile != nil && other.State == asc.SigningCheckOK &&
				other.BundleID == target.BundleID && other.ProfileType == target.ProfileType && other.TeamID == target.TeamID &&
				(linked(other) || !linked(target))
		})
		if target.Unused {
			target.problems = append(target.problems, "another stored profile for the same bundle ID and type works")
		}
	}
	for _, target := range check.targets {
		if target.certificate == nil {
			continue
		}
		if _, err := artifacts.InstallerCertificateType(target.certificate); err == nil {
			continue
		}
		target.Unused = !slices.ContainsFunc(check.targets, func(other *signingCheckTarget) bool {
			return !other.Unused && other.embeds(target.CertificateSHA256)
		})
		if target.Unused {
			target.problems = append(target.problems, "no stored profile in use embeds this certificate")
		}
	}
}

func (check *signingCheck) linkedIdentity(profile *signingCheckTarget) bool {
	return slices.ContainsFunc(check.targets, func(other *signingCheckTarget) bool {
		return other.certificate != nil && profile.embeds(other.CertificateSHA256)
	})
}

func (check *signingCheck) fixCommands(target *signingCheckTarget) []string {
	if target.certificate != nil {
		return signingCheckCertificateCommands(target)
	}
	fix := *target
	if target.State == asc.SigningCheckBundleIDMismatch {
		fix.BundleID = check.bundleID
	}
	if fix.BundleID == "" || strings.Contains(fix.BundleID, "*") || fix.ProfileType == "" {
		return nil
	}
	update := []string{"asc profiles download --id PROFILE_ID --output ./signing-new" + shared.ProvisioningProfileExtension("", fix.ProfileType)}
	if check.store {
		update = check.fixProfile(&fix, check.linkedIdentity(target))
	}
	switch {
	case target.State == asc.SigningCheckExpiring, target.State == asc.SigningCheckCertificateMismatch && !check.store:
		// fetch and push would reuse the active profile, so a new one has to
		// exist first.
		if create := check.profileCreateCommands(&fix); create != nil {
			return append(create, update...)
		}
		return nil
	default:
		return check.fixProfile(&fix, check.linkedIdentity(target))
	}
}

// profileCreateCommands create a profile for the checked identity, if any. An
// identity that no longer works needs its own replacement first.
func (check *signingCheck) profileCreateCommands(target *signingCheckTarget) []string {
	certificateID := ""
	for _, identity := range check.targets {
		if identity.certificate == nil || check.store && !target.embeds(identity.CertificateSHA256) {
			continue
		}
		if identity.State != asc.SigningCheckOK || identity.AppleState == asc.SigningCheckAppleInactive {
			return nil
		}
		certificateID = identity.AppleID
	}
	commands := []string{"asc bundle-ids list --identifier " + shared.ShellQuoteFlagValueOr(target.BundleID, "BUNDLE_ID")}
	if certificateID == "" {
		commands = append(commands, "asc certificates list --paginate")
		certificateID = "CERTIFICATE_ID"
	}
	create := "asc profiles create --name " + shared.ShellQuoteFlagValueOr(profileCreateNameForTarget(target.ProfileType, target.BundleID, check.now), "NAME") +
		" --profile-type " + target.ProfileType + " --bundle BUNDLE_ID_RESOURCE --certificate " + shared.ShellQuoteFlagValueOr(certificateID, "CERTIFICATE_ID")
	if isDeviceProfileType(target.ProfileType) {
		create += " --device DEVICE_ID"
	}
	return append(commands, create)
}

func signingCheckCertificateCommands(target *signingCheckTarget) []string {
	if target.State == asc.SigningCheckInvalid {
		return nil
	}
	certificateType := signingCheckCertificateType(target.Name)
	if certificateType == "" {
		return nil
	}
	return []string{"asc certificates create --certificate-type " + certificateType + " --generate-csr --key-out ./signing-new.key --csr-out ./signing-new.csr"}
}

// signingCheckCertificateType derives the type to create from the common name
// Apple gives a certificate.
func signingCheckCertificateType(commonName string) string {
	kind, _, _ := strings.Cut(commonName, ":")
	return map[string]string{
		"Apple Development":                   "DEVELOPMENT",
		"Apple Distribution":                  "DISTRIBUTION",
		"iPhone Developer":                    "IOS_DEVELOPMENT",
		"iPhone Distribution":                 "IOS_DISTRIBUTION",
		"Mac Developer":                       "MAC_APP_DEVELOPMENT",
		"3rd Party Mac Developer Application": "MAC_APP_DISTRIBUTION",
		"3rd Party Mac Developer Installer":   "MAC_INSTALLER_DISTRIBUTION",
	}[strings.TrimSpace(kind)]
}

// signingCheckFetchCommand creates a profile only when no active one exists.
func signingCheckFetchCommand(target *signingCheckTarget, _ bool) []string {
	command := "asc signing fetch --bundle-id " + shared.ShellQuoteFlagValueOr(target.BundleID, "BUNDLE_ID") +
		" --profile-type " + target.ProfileType + " --create-missing"
	if isDeviceProfileType(target.ProfileType) {
		command += " --all-devices"
	}
	return []string{command + " --output ./signing-new"}
}

// signingCheckPushCommand returns fixProfile for a writable store reached with
// the storage flags of this run.
func signingCheckPushCommand(storageFlags string) func(*signingCheckTarget, bool) []string {
	return func(target *signingCheckTarget, linkedIdentity bool) []string {
		command := "asc signing sync push --bundle-id " + shared.ShellQuoteFlagValueOr(target.BundleID, "BUNDLE_ID") +
			" --profile-type " + target.ProfileType + " --create-missing"
		if isDeviceProfileType(target.ProfileType) {
			command += " --device DEVICE_ID"
		}
		if linkedIdentity {
			command += " --identity IDENTITY_P12 --identity-password-file PASSWORD_FILE"
		}
		return []string{command + storageFlags}
	}
}

func signingCheckStorageFlags(fs *flag.FlagSet) string {
	var flags strings.Builder
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "offline", "minimum-validity-days", "source-format", "output", "pretty":
			return
		}
		value := f.Value.String()
		placeholder := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		quoted := placeholder
		if strings.HasSuffix(f.Name, "-file") {
			quoted = shared.ShellQuotePathOr(value, placeholder, runtime.GOOS)
		} else if sanitizeRepoURLForOutput(value) == value {
			quoted = shared.ShellQuoteFlagValueOr(value, placeholder)
		}
		flags.WriteString(" --" + f.Name + " " + quoted)
	})
	return flags.String()
}

func isSigningCheckTeamCertificate(certificateType string) bool {
	return !strings.HasPrefix(certificateType, "PASS_TYPE_ID") && !strings.HasPrefix(certificateType, "APPLE_PAY") && certificateType != "IDENTITY_ACCESS"
}

func sortedSigningCheckKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func listSigningCheckProfiles(ctx context.Context, d *shared.Deps, client *asc.Client) ([]asc.Resource[asc.ProfileAttributes], error) {
	get := func(ctx context.Context, options ...asc.ProfilesOption) (asc.PaginatedResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetProfiles(requestCtx, options...)
	}
	all, err := d.PaginateWithSpinner(ctx, func(ctx context.Context) (asc.PaginatedResponse, error) {
		return get(ctx, asc.WithProfilesFields([]string{"name", "profileType", "profileState", "uuid"}), asc.Limit[asc.ProfilesOption](200))
	}, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return get(ctx, asc.NextURL[asc.ProfilesOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	response, ok := all.(*asc.ProfilesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", all)
	}
	return response.Data, nil
}

func listSigningCheckCertificates(ctx context.Context, d *shared.Deps, client *asc.Client) ([]asc.Resource[asc.CertificateAttributes], error) {
	get := func(ctx context.Context, options ...asc.CertificatesOption) (asc.PaginatedResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetCertificates(requestCtx, options...)
	}
	all, err := d.PaginateWithSpinner(ctx, func(ctx context.Context) (asc.PaginatedResponse, error) {
		return get(ctx, asc.Limit[asc.CertificatesOption](200))
	}, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return get(ctx, asc.NextURL[asc.CertificatesOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	response, ok := all.(*asc.CertificatesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", all)
	}
	return response.Data, nil
}

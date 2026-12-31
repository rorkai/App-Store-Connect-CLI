package signing

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"go.mozilla.org/pkcs7"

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
  expired               the certificate or profile expired, or every certificate in the profile did
  untrusted             the profile is not signed by Apple
  invalid               App Store Connect marks the profile INVALID, or the certificate is not valid yet
  not-found             App Store Connect does not list it, for example because it was revoked or deleted
  certificate-mismatch  the profile does not embed the certificate
  other-team            the file belongs to another team than the API key, so its state at Apple is unknown`

const signingCheckLimitsHelp = `App Store Connect does not say why a profile is invalid or a certificate is
missing. The check does not compare the profile with the entitlements of the app
or with the registered devices. notChecked in the output lists these limits and
every file whose state at Apple is unknown. If no file belongs to the team of
the API key, the command fails without a report and names both teams. --offline
sends no request and checks only dates and whether the files match.

Any state but ok exits 1 after the report. fixCommands holds commands that
create a replacement, or only read when the check cannot tell which one fits.
None of them deletes or revokes anything.`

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
			fingerprint, err := normalizeCertificateFingerprint(*identitySHA256)
			if err != nil {
				return d.UsageErr(err)
			}
			if fingerprint == "" && *identitySHA256 != "" {
				return d.InvalidUsageError("--identity-sha256 must be a 64-character SHA-256 certificate fingerprint")
			}

			check := signingCheck{now: d.Now(), bundleID: strings.TrimSpace(*bundleID), minimumValidityDays: *minimumValidityDays}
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
				identity, err := loadPKCS12Identity(*identityPath, string(password), fingerprint)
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
				check.addProfile(*profilePath, "", data, profile)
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
	// certificateExpires is the latest end of the certificates that the profile
	// embeds. In a store, only stored certificates count.
	certificateExpires time.Time
	// pullRefuses marks an unexpired profile that makes a pull for its bundle
	// ID fail, even when another profile works.
	pullRefuses bool
	// noFix marks a file that no command of this run's API key repairs.
	noFix    bool
	problems []string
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
	// links maps a stored profile to the certificate of the identity that a
	// pull restores with it. Without links, the embedded certificates decide.
	links map[string]string
	// pushFlags reach the store again. It is empty when asc cannot write to it.
	pushFlags string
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

func (check *signingCheck) addProfile(path, profileType string, data []byte, profile *identityMobileProvision) {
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
	if err := verifySigningCheckProfileTrust(data, profile, check.now); err != nil {
		target.problem(asc.SigningCheckUntrusted, "%v", err)
	}
	check.targets = append(check.targets, target)
}

// verifySigningCheckProfileTrust accepts the signer of iOS and tvOS profiles
// like resign, and the one of Mac profiles. The chain is checked for the time
// the profile was made, because it outlives its signer's certificate.
func verifySigningCheckProfileTrust(data []byte, profile *identityMobileProvision, now time.Time) error {
	signed, err := pkcs7.Parse(data)
	if err != nil {
		return errors.New("the profile is not signed CMS data")
	}
	if created := profile.CreationDate; !created.IsZero() && created.Before(now) {
		now = created
	}
	if signer := signed.GetOnlySigner(); signer != nil && signer.Subject.CommonName == "Mac OS X Provisioning Profile Signing" &&
		slices.Equal(signer.Subject.Organization, []string{"Apple Inc."}) && signer.Issuer.CommonName == "Apple Worldwide Developer Relations Certification Authority" {
		return verifySigningProfileChain(signed, now)
	}
	return signingRunProfileTrustFn(signed, nil, now)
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
	check.judgeCertificateFiles()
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
			if !target.noFix {
				target.FixCommands = check.fixCommands(target)
			}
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

// judgeCertificateFiles reports the profiles of a signing sync store that a pull
// for one bundle ID refuses: it needs a stored .cer file that the profile
// embeds, and the one of a linked identity.
func (check *signingCheck) judgeCertificateFiles() {
	if check.links == nil {
		return
	}
	for _, target := range check.targets {
		if target.profile == nil {
			continue
		}
		link := check.links[target.Path]
		if !slices.ContainsFunc(check.certificates, func(certificate *x509.Certificate) bool {
			fingerprint := signingCertificateSHA256(certificate)
			return target.embeds(fingerprint) && (link == "" || link == fingerprint)
		}) {
			target.problem(asc.SigningCheckCertificateMissing, "the store has no matching .cer file, so asc signing sync pull --bundle-id refuses the profile")
			target.pullRefuses = target.expires.After(check.now)
		}
	}
}

// judgeExpiring runs last because every other problem matters more.
func (check *signingCheck) judgeExpiring() {
	limit := check.now.Add(time.Duration(check.minimumValidityDays) * 24 * time.Hour)
	for _, target := range check.targets {
		switch {
		case target.State != asc.SigningCheckOK:
		case target.expires.Before(limit):
			target.problem(asc.SigningCheckExpiring, "expires in %d day(s), sooner than the %d required", target.DaysRemaining, check.minimumValidityDays)
		case !target.certificateExpires.IsZero() && target.certificateExpires.Before(limit):
			target.problem(asc.SigningCheckExpiring, "the last usable certificate that the profile embeds expires at %s, sooner than the %d day(s) required", target.certificateExpires.UTC().Format(time.RFC3339), check.minimumValidityDays)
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
	latest := check.latestValidEnd(parseSigningCheckCertificates(target.profile.DeveloperCertificates))
	target.certificateExpires = latest
	if latest.IsZero() {
		target.problem(asc.SigningCheckExpired, "the profile embeds no certificate that is valid now")
	}
	if len(stored) == 0 && !check.store {
		return
	}
	var embedded []*x509.Certificate
	for _, certificate := range stored {
		if target.embeds(signingCertificateSHA256(certificate)) {
			embedded = append(embedded, certificate)
		}
	}
	switch {
	case len(embedded) == 0 && check.store:
		target.problem(asc.SigningCheckCertificateMismatch, "the profile embeds none of the stored certificates")
	case len(embedded) == 0:
		target.problem(asc.SigningCheckCertificateMismatch, "the profile does not embed the certificate of --identity")
	case check.store && !latest.IsZero():
		target.certificateExpires = check.latestValidEnd(embedded)
		if target.certificateExpires.IsZero() {
			target.problem(asc.SigningCheckExpired, "every stored certificate that the profile embeds expired or is not valid yet")
		}
	}
}

// latestValidEnd returns the latest end of the certificates that are valid now.
func (check *signingCheck) latestValidEnd(certificates []*x509.Certificate) time.Time {
	var latest time.Time
	for _, certificate := range certificates {
		if !check.now.Before(certificate.NotBefore) && certificate.NotAfter.After(check.now) && certificate.NotAfter.After(latest) {
			latest = certificate.NotAfter
		}
	}
	return latest
}

func parseSigningCheckCertificates(contents [][]byte) []*x509.Certificate {
	var certificates []*x509.Certificate
	for _, content := range contents {
		if certificate, err := x509.ParseCertificate(content); err == nil {
			certificates = append(certificates, certificate)
		}
	}
	return certificates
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
			switch profile.Attributes.ProfileState {
			case asc.ProfileStateActive:
				target.AppleState = asc.SigningCheckAppleActive
			case asc.ProfileStateInvalid:
				target.AppleState = asc.SigningCheckAppleInvalid
				target.problem(asc.SigningCheckInvalid, "App Store Connect reports the profile as INVALID; a changed App ID capability or a revoked certificate can cause this")
			default:
				check.gaps = append(check.gaps, asc.SigningCheckGap{Path: target.Path, Reason: "App Store Connect lists the profile without a state asc knows."})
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
	var unreadable []string
	for _, certificate := range certificates {
		parsed, ok := parseSigningCertificateContent(certificate.Attributes)
		if !ok {
			unreadable = append(unreadable, certificate.Attributes.SerialNumber)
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
	return check.judgeMissing(matched, names, teams, unreadable)
}

// judgeMissing reports the targets App Store Connect did not list. Files of a
// team the API key does not belong to say nothing about their state.
// unreadable holds the serial numbers of listed certificates without content.
func (check *signingCheck) judgeMissing(matched map[*signingCheckTarget]bool, names map[string]string, teams map[string]struct{}, unreadable []string) error {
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
			target.noFix = true
			unknown(fmt.Sprintf("The file belongs to team %s, but the API key belongs to team %s.", target.TeamID, keyTeams))
			target.problem(asc.SigningCheckOtherTeam, "the file belongs to team %s and the API key to team %s, so its state at Apple is unknown", target.TeamID, keyTeams)
			continue
		}
		if target.certificate != nil {
			if kind, err := artifacts.InstallerCertificateType(target.certificate); err == nil && kind == "Developer ID Installer" {
				unknown("The App Store Connect API does not list Developer ID Installer certificates.")
				continue
			}
			if slices.ContainsFunc(unreadable, func(serial string) bool { return signingCheckSerialMayMatch(target.certificate, serial) }) {
				unknown("App Store Connect lists a certificate that may be this one, but not its content.")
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

func signingCheckSerialMayMatch(certificate *x509.Certificate, serial string) bool {
	listed, ok := new(big.Int).SetString(strings.TrimSpace(serial), 16)
	return !ok || listed.Cmp(certificate.SerialNumber) == 0
}

// markUnused finds stored files that a working one replaces: a profile whose
// bundle ID and known type another working profile has, and an identity that
// only such profiles embed. A profile with an identity is replaced only by
// another one with an identity.
func (check *signingCheck) markUnused() {
	if !check.store {
		return
	}
	linked := func(target *signingCheckTarget) bool { return len(check.linkedIdentities(target)) > 0 }
	for _, target := range check.targets {
		if target.profile == nil || target.ProfileType == "" || target.State == asc.SigningCheckOK {
			continue
		}
		replaced := slices.ContainsFunc(check.targets, func(other *signingCheckTarget) bool {
			return other.profile != nil && other.State == asc.SigningCheckOK &&
				other.BundleID == target.BundleID && other.ProfileType == target.ProfileType && other.TeamID == target.TeamID &&
				(linked(other) || !linked(target))
		})
		if replaced {
			target.problems = append(target.problems, "another stored profile for the same bundle ID and type works")
			// A push stores the certificates of the working profile only.
			target.Unused, target.noFix = !target.pullRefuses, true
			if target.pullRefuses {
				target.problems = append(target.problems, "asc signing sync pull without --bundle-id or --targets-file does not need the .cer file")
			}
		}
	}
	for _, target := range check.targets {
		if target.certificate == nil {
			continue
		}
		if _, err := artifacts.InstallerCertificateType(target.certificate); err == nil {
			continue
		}
		embedded, inUse, fixable := false, false, false
		for _, other := range check.targets {
			if other.embeds(target.CertificateSHA256) {
				embedded = true
				inUse = inUse || !other.Unused
				fixable = fixable || !other.noFix
			}
		}
		target.Unused = embedded && !inUse
		// A new certificate does not repair a profile that another one replaces.
		target.noFix = target.noFix || embedded && !fixable
		if target.Unused {
			target.problems = append(target.problems, "every stored profile that embeds this certificate is unused")
		}
	}
}

// linkedIdentities returns the identities that come with a profile.
func (check *signingCheck) linkedIdentities(profile *signingCheckTarget) []*signingCheckTarget {
	var identities []*signingCheckTarget
	for _, other := range check.targets {
		switch {
		case other.certificate == nil:
		case !check.store:
			identities = append(identities, other)
		case check.links == nil && profile.embeds(other.CertificateSHA256), check.links != nil && check.links[profile.Path] == other.CertificateSHA256:
			identities = append(identities, other)
		}
	}
	return identities
}

func (check *signingCheck) fixCommands(target *signingCheckTarget) []string {
	if target.certificate != nil {
		return signingCheckCertificateCommands(target)
	}
	fix := *target
	if check.bundleID != "" {
		fix.BundleID = check.bundleID
	}
	if fix.BundleID == "" || strings.Contains(fix.BundleID, "*") || fix.ProfileType == "" {
		return nil
	}
	identities := check.linkedIdentities(target)
	expiring := target.State == asc.SigningCheckExpiring
	if check.pushFlags != "" && !expiring {
		return []string{signingCheckPushCommand(&fix, len(identities) > 0, check.pushFlags)}
	}
	if len(identities) == 0 && !expiring {
		return []string{signingCheckFetchCommand(&fix)}
	}
	// fetch and push would reuse an active profile, and fetch may pick another
	// certificate, so the new profile has to name the one of the identity.
	bundle := "asc bundle-ids list --identifier " + shared.ShellQuoteFlagValueOr(fix.BundleID, "BUNDLE_ID")
	certificateID := ""
	for _, identity := range identities {
		if identity.State == asc.SigningCheckOK && identity.AppleState == asc.SigningCheckAppleActive {
			certificateID = identity.AppleID
		}
	}
	if certificateID == "" {
		if slices.ContainsFunc(identities, func(identity *signingCheckTarget) bool { return identity.State != asc.SigningCheckOK }) {
			// The identity needs its own replacement first.
			return nil
		}
		return []string{bundle, "asc certificates list --paginate"}
	}
	commands := []string{bundle}
	create := "asc profiles create --name " + shared.ShellQuoteFlagValueOr(profileCreateNameForTarget(fix.ProfileType, fix.BundleID, check.now), "NAME") +
		" --profile-type " + shared.ShellQuoteFlagValueOr(fix.ProfileType, "PROFILE_TYPE") + " --bundle BUNDLE_ID_RESOURCE --certificate " + shared.ShellQuoteFlagValueOr(certificateID, "CERTIFICATE_ID")
	if isDeviceProfileType(fix.ProfileType) {
		commands = append(commands, "asc devices list --paginate")
		create += " --device DEVICE_ID"
	}
	commands = append(commands, create)
	if check.pushFlags != "" {
		return append(commands, signingCheckPushCommand(&fix, true, check.pushFlags))
	}
	return append(commands, "asc profiles download --id PROFILE_ID --output ./signing-new"+shared.ProvisioningProfileExtension("", fix.ProfileType))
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
func signingCheckFetchCommand(target *signingCheckTarget) string {
	command := "asc signing fetch --bundle-id " + shared.ShellQuoteFlagValueOr(target.BundleID, "BUNDLE_ID") +
		" --profile-type " + shared.ShellQuoteFlagValueOr(target.ProfileType, "PROFILE_TYPE") + " --create-missing"
	if isDeviceProfileType(target.ProfileType) {
		command += " --all-devices"
	}
	return command + " --output ./signing-new"
}

// signingCheckPushCommand creates a profile only when no active one exists and
// stores it.
func signingCheckPushCommand(target *signingCheckTarget, linkedIdentity bool, storageFlags string) string {
	command := "asc signing sync push --bundle-id " + shared.ShellQuoteFlagValueOr(target.BundleID, "BUNDLE_ID") +
		" --profile-type " + shared.ShellQuoteFlagValueOr(target.ProfileType, "PROFILE_TYPE") + " --create-missing"
	if isDeviceProfileType(target.ProfileType) {
		command += " --device DEVICE_ID"
	}
	if linkedIdentity {
		command += " --identity IDENTITY_P12 --identity-password-file PASSWORD_FILE"
	}
	return command + storageFlags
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

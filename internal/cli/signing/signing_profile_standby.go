package signing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// A profile is replaced under its own name, and App Store Connect accepts a
// name only once, so the old profile has to be deleted before the new one
// exists. A standby, a copy of the new profile with a temporary name, can sign
// in between. Its name holds the ID and the name of the profile it stands in
// for, so a later run can finish an interrupted replacement:
//
//	asc-standby-<ID>.n.<name>
//	asc-standby-<ID>.t.<name without its "<profile type>-" prefix>
//	asc-standby-<ID>.h.<hash of a name that does not fit>
const standbyProfilePrefix = "asc-standby-"

func standbyProfileName(replacedID, profileType, name string) string {
	prefix, kind, rest := standbyProfilePrefix+replacedID, ".n.", name
	if trimmed, ok := strings.CutPrefix(name, profileType+"-"); ok {
		kind, rest = ".t.", trimmed
	}
	if full := prefix + kind + rest; utf8.RuneCountInString(full) <= maxProfileNameLength {
		return full
	}
	return prefix + ".h." + profileNameHash(name)
}

// parseStandbyProfileName returns the ID and the name of the profile a standby
// stands in for. The name is empty when it did not fit.
func parseStandbyProfileName(standbyName, profileType string) (replacedID, name string, ok bool) {
	rest, ok := strings.CutPrefix(standbyName, standbyProfilePrefix)
	if !ok {
		return "", "", false
	}
	parts := strings.SplitN(rest, ".", 3)
	if len(parts) != 3 || !isPlainResourceID(parts[0]) || parts[2] == "" {
		return "", "", false
	}
	switch parts[1] {
	case "n":
		return parts[0], parts[2], true
	case "t":
		return parts[0], profileType + "-" + parts[2], true
	case "h":
		return parts[0], "", true
	default:
		return "", "", false
	}
}

// isPlainResourceID accepts the form Apple's profile IDs have, because an ID
// from a name ends up in a request path.
func isPlainResourceID(id string) bool {
	return id != "" && !strings.ContainsFunc(id, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	})
}

// ownsReplacedProfile reports whether the profile a standby names is gone, or
// has the name it stands in for and the same bundle ID and profile type. A name
// proves nothing, so a profile that fails this check is never deleted. An error
// means that the check could not be made.
func ownsReplacedProfile(ctx context.Context, client *asc.Client, options signingAssetsOptions, standby asc.Resource[asc.ProfileAttributes]) (bool, error) {
	replacedID, _, _ := parseStandbyProfileName(standby.Attributes.Name, options.ProfileType)
	replaced, err := client.GetProfile(ctx, replacedID)
	if asc.IsNotFound(err) {
		return true, nil
	}
	if err == nil && standbyProfileName(replacedID, options.ProfileType, replaced.Data.Attributes.Name) == standby.Attributes.Name && strings.EqualFold(strings.TrimSpace(replaced.Data.Attributes.ProfileType), options.ProfileType) {
		var bundleID *asc.BundleIDResponse
		if bundleID, err = client.GetProfileBundleID(ctx, replacedID); err == nil && bundleID.Data.ID == options.BundleIDResourceID {
			return true, nil
		}
		if asc.IsNotFound(err) {
			// Only the profile itself can tell that it was deleted in between.
			if _, goneErr := client.GetProfile(ctx, replacedID); asc.IsNotFound(goneErr) {
				return true, nil
			}
		}
	}
	if err != nil {
		return false, err
	}
	warnStandbyLeftAlone(options, standby, "it has another name, bundle ID, or profile type")
	return false, nil
}

func warnStandbyLeftAlone(options signingAssetsOptions, standby asc.Resource[asc.ProfileAttributes], reason string) {
	if options.Stderr != nil {
		replacedID, _, _ := parseStandbyProfileName(standby.Attributes.Name, options.ProfileType)
		fmt.Fprintf(options.Stderr, "Warning: profiles %s and %s (%q) were left alone; the name says that the second replaces the first, but %s\n", replacedID, standby.ID, standby.Attributes.Name, reason)
	}
}

func isStandbyFor(standby, profile asc.Resource[asc.ProfileAttributes], profileType string) bool {
	replacedID, _, ok := parseStandbyProfileName(standby.Attributes.Name, profileType)
	return ok && standby.ID != profile.ID &&
		(replacedID == profile.ID || standbyProfileName(replacedID, profileType, profile.Attributes.Name) == standby.Attributes.Name)
}

// separateStandbyProfiles sets aside the standbys whose own profile is there.
// A standby without it is the only copy left and stays usable.
func separateStandbyProfiles(profiles []asc.Resource[asc.ProfileAttributes], profileType string) (usable, leftovers []asc.Resource[asc.ProfileAttributes]) {
	for _, profile := range profiles {
		leftover := false
		for _, other := range profiles {
			leftover = leftover || isStandbyFor(profile, other, profileType)
		}
		if leftover {
			leftovers = append(leftovers, profile)
		} else {
			usable = append(usable, profile)
		}
	}
	return usable, leftovers
}

// standbyMatches reports whether a standby an earlier run made has exactly the
// certificates and devices of the profile this run would create.
func standbyMatches(ctx context.Context, client *asc.Client, standbyID string, certificates []asc.Resource[asc.CertificateAttributes], deviceIDs []string) (bool, error) {
	embedded, _, err := listProfileCertificates(ctx, client, standbyID)
	if err != nil {
		return false, fmt.Errorf("list certificates of temporary profile %s: %w", standbyID, err)
	}
	devices, err := listProfileDevices(ctx, client, standbyID)
	if err != nil {
		return false, err
	}
	added, removed := diffDeviceIDs(deviceResourceIDs(devices, false), deviceIDs)
	return len(added) == 0 && len(removed) == 0 &&
		slices.Equal(uniqueSortedSigningSyncStrings(extractIDs(embedded)), uniqueSortedSigningSyncStrings(extractIDs(certificates))), nil
}

// ownedLeftoverStandbys returns the standbys that an interrupted replacement of
// profile left behind.
func ownedLeftoverStandbys(ctx context.Context, client *asc.Client, options signingAssetsOptions, profile asc.Resource[asc.ProfileAttributes], standbys []asc.Resource[asc.ProfileAttributes]) []asc.Resource[asc.ProfileAttributes] {
	var leftovers []asc.Resource[asc.ProfileAttributes]
	for _, standby := range standbys {
		if !isStandbyFor(standby, profile, options.ProfileType) {
			continue
		}
		owned := standbyProfileName(profile.ID, options.ProfileType, profile.Attributes.Name) == standby.Attributes.Name
		if !owned {
			var err error
			if owned, err = ownsReplacedProfile(ctx, client, options, standby); err != nil {
				warnStandbyLeftAlone(options, standby, fmt.Sprintf("the first could not be checked: %v", err))
			}
		}
		if owned {
			leftovers = append(leftovers, standby)
		}
	}
	return leftovers
}

// adoptStandbys reuses the copy that an interrupted replacement of the same
// profile left, and marks the other leftovers for deletion.
func (replacement *profileReplacement) adoptStandbys(ctx context.Context, client *asc.Client, options signingAssetsOptions, leftovers []asc.Resource[asc.ProfileAttributes], certificates []asc.Resource[asc.CertificateAttributes], deviceIDs []string) error {
	profile := replacement.Profile
	for _, leftover := range replacedByLeftovers(leftovers, profile, options.ProfileType) {
		if replacedID, _, _ := parseStandbyProfileName(leftover.Attributes.Name, options.ProfileType); replacedID == profile.ID {
			// The old profile is deleted next, so the copy has to be what this
			// run would create.
			current, err := standbyMatches(ctx, client, leftover.ID, certificates, deviceIDs)
			if err != nil {
				return err
			}
			if !current {
				return fmt.Errorf("profile %s (%q) was not replaced: %w", profile.ID, profile.Attributes.Name, errStandbyInTheWay(leftover))
			}
			replacement.Standby = &leftover
			continue
		}
		replacement.Leftovers = append(replacement.Leftovers, leftover)
	}
	return nil
}

// errStandbyInTheWay asks for the deletion of a standby that this run cannot
// use and that keeps the name a new one needs.
func errStandbyInTheWay(standby asc.Resource[asc.ProfileAttributes]) error {
	return fmt.Errorf("temporary profile %s (%q) of an earlier run cannot be used and its name is needed; check it with asc profiles view --id %q, delete it with asc profiles delete --id %q --confirm, then run the same command again", standby.ID, standby.Attributes.Name, standby.ID, standby.ID)
}

// checkReplacementProfile refuses to rely on a created profile that cannot
// sign, because the next step deletes the one it stands in for.
func checkReplacementProfile(profile *asc.ProfileResponse, now time.Time) error {
	switch {
	case strings.TrimSpace(profile.Data.ID) == "":
		return errors.New("created profile has no ID")
	case profile.Data.Attributes.ProfileState != asc.ProfileStateActive:
		return fmt.Errorf("created profile %s is not active (state %q)", profile.Data.ID, profile.Data.Attributes.ProfileState)
	case asc.ProfileExpirationPassed(profile.Data.Attributes.ExpirationDate, now):
		return fmt.Errorf("created profile %s has already expired", profile.Data.ID)
	}
	return nil
}

// profileMutator sends the writes of one profile creation or replacement. Each
// gets its own request context so a slow deletion cannot exhaust the time left
// to create the replacement.
type profileMutator struct {
	ctx          context.Context
	client       *asc.Client
	options      signingAssetsOptions
	certificates []asc.Resource[asc.CertificateAttributes]
	deviceIDs    []string
}

func (m profileMutator) requestContext() (context.Context, context.CancelFunc, error) {
	if m.options.CreateContext == nil {
		return m.ctx, func() {}, nil
	}
	requestCtx, cancel := m.options.CreateContext()
	if requestCtx == nil {
		if cancel != nil {
			cancel()
		}
		return nil, nil, errors.New("profile create context is nil")
	}
	return requestCtx, cancel, nil
}

func (m profileMutator) create(name string) (*asc.ProfileResponse, error) {
	requestCtx, cancel, err := m.requestContext()
	if err != nil {
		return nil, err
	}
	defer cancel()
	return createProfile(requestCtx, m.client, m.options.BundleIDResourceID, name, m.options.ProfileType, extractIDs(m.certificates), m.deviceIDs)
}

var errUnusableProfileDeleted = errors.New("it was deleted again")

// createUsable creates a profile of a replacement. One that cannot sign is
// deleted again, so its name is free for the next run; if that fails, the
// profile is returned with the error.
func (m profileMutator) createUsable(name string) (*asc.ProfileResponse, error) {
	profile, err := m.create(name)
	if err != nil {
		return nil, err
	}
	if err := checkReplacementProfile(profile, m.options.Now()); err != nil {
		if profile.Data.ID == "" {
			return nil, err
		}
		if deleteErr := m.delete(profile.Data.ID); deleteErr != nil {
			return profile, fmt.Errorf("%w; deleting it failed: %w", err, deleteErr)
		}
		return nil, fmt.Errorf("%w; %w", err, errUnusableProfileDeleted)
	}
	return profile, nil
}

// delete reports success for a profile that is already gone.
func (m profileMutator) delete(profileID string) error {
	requestCtx, cancel, err := m.requestContext()
	if err != nil {
		return err
	}
	defer cancel()
	if err := m.client.DeleteProfile(requestCtx, profileID); err != nil && !asc.IsNotFound(err) {
		return err
	}
	return nil
}

// standbyNameTaken names the earlier copy that keeps the temporary name, such
// as one that became invalid and is therefore no longer found as active.
func (m profileMutator) standbyNameTaken(standbyName string, err error) error {
	requestCtx, cancel, contextErr := m.requestContext()
	if contextErr != nil {
		return err
	}
	defer cancel()
	profiles, listErr := m.client.GetProfiles(requestCtx, asc.WithProfilesFilterName(standbyName))
	if listErr != nil {
		return err
	}
	for _, profile := range profiles.Data {
		if profile.Attributes.Name == standbyName {
			return fmt.Errorf("%w: %w", errStandbyInTheWay(profile), err)
		}
	}
	return err
}

// replace puts a same-name profile in the place of replacement.Profile.
func (m profileMutator) replace(profileName string, replacement *profileReplacement) (*asc.ProfileResponse, error) {
	old, lifecycle := replacement.Profile, replacement.Lifecycle
	if m.options.Progress != nil {
		m.options.Progress.ReplacementAttempted = true
	}
	if replacement.Standby == nil {
		standbyName := standbyProfileName(old.ID, m.options.ProfileType, old.Attributes.Name)
		lifecycle.TemporaryProfileName = standbyName
		created, err := m.createUsable(standbyName)
		if err != nil {
			remains := ""
			if asc.IsProfileNameTakenError(err) {
				err = m.standbyNameTaken(standbyName, err)
			}
			if created != nil {
				lifecycle.TemporaryProfileID = created.Data.ID
			} else if asc.UploadCommitRefused(m.ctx, err) || errors.Is(err, errUnusableProfileDeleted) {
				lifecycle.TemporaryProfileName = ""
			} else {
				remains = " and may exist"
			}
			return nil, fmt.Errorf("profile %s (%q) was not replaced; creating the temporary profile %q failed%s: %w", old.ID, old.Attributes.Name, standbyName, remains, err)
		}
		created.Data.Attributes.Name = standbyName
		replacement.Standby = &created.Data
	}
	standby := *replacement.Standby
	lifecycle.TemporaryProfileID, lifecycle.TemporaryProfileName = standby.ID, standby.Attributes.Name
	recovery := "run the same command again to finish the replacement"
	if _, name, _ := parseStandbyProfileName(standby.Attributes.Name, m.options.ProfileType); name == "" {
		recovery += "; the original name does not fit in the temporary one, so the new profile may get a default name"
	}

	if err := m.delete(old.ID); err != nil {
		// App Store Connect may have applied a request that failed.
		lifecycle.ReplacedProfileState = asc.SigningSyncReplacedProfileUnknown
		return nil, fmt.Errorf("delete replaced profile %s: %w; temporary profile %s (%q) can sign, %s", old.ID, err, standby.ID, standby.Attributes.Name, recovery)
	}
	lifecycle.ReplacedProfileState = asc.SigningSyncReplacedProfileDeleted
	if m.options.Progress != nil {
		m.options.Progress.ProfileCreateAttempted = true
	}
	profile, err := m.createUsable(profileName)
	if err != nil {
		return nil, fmt.Errorf("profile %s (%q) was deleted but its replacement was not created; temporary profile %s (%q) can sign in its place, %s: %w", old.ID, old.Attributes.Name, standby.ID, standby.Attributes.Name, recovery, err)
	}
	lifecycle.ProfileID = profile.Data.ID
	m.deleteLeftovers(lifecycle, append([]asc.Resource[asc.ProfileAttributes]{standby}, replacement.Leftovers...))
	return profile, nil
}

// deleteLeftovers deletes profiles that are no longer needed. The command has
// done its work, so a failure is a warning, and the receipt names the profile.
func (m profileMutator) deleteLeftovers(lifecycle *asc.SigningSyncProfileLifecycle, profiles []asc.Resource[asc.ProfileAttributes]) {
	lifecycle.TemporaryProfileID, lifecycle.TemporaryProfileName = "", ""
	for _, profile := range profiles {
		err := m.delete(profile.ID)
		if err == nil {
			continue
		}
		lifecycle.TemporaryProfileID, lifecycle.TemporaryProfileName = profile.ID, profile.Attributes.Name
		if m.options.Stderr != nil {
			fmt.Fprintf(m.options.Stderr, "Warning: profile %s (%q) is no longer needed but may still exist; check it with asc profiles view --id %q: %v\n", profile.ID, profile.Attributes.Name, profile.ID, err)
		}
	}
}

// replacedByLeftovers lists the leftover standbys after the profiles they stood
// in for, except the profile in use, as a signing repository may hold both.
func replacedByLeftovers(leftovers []asc.Resource[asc.ProfileAttributes], profile asc.Resource[asc.ProfileAttributes], profileType string) []asc.Resource[asc.ProfileAttributes] {
	var replaced []asc.Resource[asc.ProfileAttributes]
	for _, leftover := range leftovers {
		if id, name, ok := parseStandbyProfileName(leftover.Attributes.Name, profileType); ok && id != profile.ID {
			replaced = append(replaced, asc.Resource[asc.ProfileAttributes]{ID: id, Attributes: asc.ProfileAttributes{Name: name}})
		}
	}
	return append(replaced, leftovers...)
}

// settleLeftovers deletes what an interrupted replacement of a profile left in
// App Store Connect, once the profile itself is current. The preflight lets a
// push drop the stored files of those profiles as well.
func settleLeftovers(ctx context.Context, client *asc.Client, options signingAssetsOptions, profile asc.Resource[asc.ProfileAttributes], certificates, associated []asc.Resource[asc.CertificateAttributes], leftovers []asc.Resource[asc.ProfileAttributes], lifecycle *asc.SigningSyncProfileLifecycle) error {
	if len(leftovers) == 0 {
		return nil
	}
	replaced := replacedByLeftovers(leftovers, profile, options.ProfileType)
	if options.BeforeCreate != nil {
		if err := options.BeforeCreate(profileCreatePlan{ProfileName: profile.Attributes.Name, Certificates: certificates, ProfileCertificates: associated, Replaced: replaced}); err != nil {
			return fmt.Errorf("preflight before deleting temporary profiles: %w", err)
		}
	}
	lifecycle.ReplacedProfileID, lifecycle.ReplacedProfileName = replaced[0].ID, replaced[0].Attributes.Name
	lifecycle.ReplacedProfileState = asc.SigningSyncReplacedProfileDeleted
	profileMutator{ctx: ctx, client: client, options: options}.deleteLeftovers(lifecycle, replaced)
	if lifecycle.TemporaryProfileID == replaced[0].ID {
		lifecycle.ReplacedProfileState = asc.SigningSyncReplacedProfileUnknown
	}
	return nil
}

// finishStandbyReplacement creates the profile that an earlier run deleted,
// under its own name, and deletes the standby.
func finishStandbyReplacement(ctx context.Context, client *asc.Client, options signingAssetsOptions, standby asc.Resource[asc.ProfileAttributes], certificates *asc.CertificatesResponse, associated []asc.Resource[asc.CertificateAttributes], resolveDesiredDevices func() ([]string, error)) (*asc.ProfileResponse, *asc.CertificatesResponse, bool, error) {
	replacedID, name, _ := parseStandbyProfileName(standby.Attributes.Name, options.ProfileType)
	lifecycle := &asc.SigningSyncProfileLifecycle{Action: asc.SigningSyncLifecycleRenewed, ReplacedProfileID: replacedID, ReplacedProfileName: name}
	if options.ForceForNewDevices {
		lifecycle.Action = asc.SigningSyncLifecycleDevicesRefreshed
	} else if options.ForceForNewCertificate {
		lifecycle.Action = asc.SigningSyncLifecycleCertificateReplaced
	}
	var devices []string
	if isDeviceProfileType(options.ProfileType) {
		current, err := listProfileDevices(ctx, client, standby.ID)
		if err != nil {
			return nil, nil, false, err
		}
		devices = deviceResourceIDs(current, true)
		if options.ForceForNewDevices || (len(options.DeviceIDs) > 0 && !options.ForceForNewCertificate) {
			if devices, err = resolveDesiredDevices(); err != nil {
				return nil, nil, false, err
			}
		}
		if options.ForceForNewCertificate && len(devices) == 0 {
			return nil, nil, false, fmt.Errorf("profile %s (%q) was not replaced: it has no enabled devices to keep", standby.ID, standby.Attributes.Name)
		}
		lifecycle.DevicesAdded, lifecycle.DevicesRemoved = diffDeviceIDs(deviceResourceIDs(current, false), devices)
	}
	if options.Progress != nil {
		options.Progress.Lifecycle = lifecycle
	}
	now, profileName := options.Now(), name
	if profileName == "" {
		profileName = profileCreateNameForTarget(options.ProfileType, options.BundleIdentifier, now)
	}
	for rotation := 2; ; rotation++ {
		created, err := createSigningProfile(ctx, client, options, profileName, certificates.Data, devices, &profileReplacement{
			Profile:      asc.Resource[asc.ProfileAttributes]{ID: replacedID, Attributes: asc.ProfileAttributes{Name: name}},
			Lifecycle:    lifecycle,
			Certificates: associated,
			Standby:      &standby,
		})
		if err == nil {
			return created, certificates, true, nil
		}
		if name != "" || !asc.IsProfileNameTakenError(err) || rotation > maxProfileNameRotations {
			return nil, nil, false, err
		}
		profileName = rotatedProfileCreateName(options.ProfileType, options.BundleIdentifier, now, rotation)
	}
}

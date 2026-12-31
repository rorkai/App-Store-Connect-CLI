package signing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// appleSiliconMacUDID matches the provisioning UDID format of Apple silicon
// Macs (for example 00008103-001A2B3C4D5E6F70). Intel Macs use the hardware
// UUID format and cannot run iOS apps, so they are never added to iOS
// profiles.
var appleSiliconMacUDID = &lazyregexp.Regexp{Expr: `^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{16}$`}

// isDeviceProfileType reports whether a profile type carries an explicit
// device list that --force-for-new-devices can refresh.
func isDeviceProfileType(profileType string) bool {
	switch strings.ToUpper(strings.TrimSpace(profileType)) {
	case "IOS_APP_DEVELOPMENT", "IOS_APP_ADHOC",
		"TVOS_APP_DEVELOPMENT", "TVOS_APP_ADHOC",
		"MAC_APP_DEVELOPMENT", "MAC_CATALYST_APP_DEVELOPMENT":
		return true
	default:
		return false
	}
}

// supportsMacDeviceInclusion reports whether Apple silicon Macs can run the
// iOS app a profile type provisions.
func supportsMacDeviceInclusion(profileType string) bool {
	switch strings.ToUpper(strings.TrimSpace(profileType)) {
	case "IOS_APP_DEVELOPMENT", "IOS_APP_ADHOC":
		return true
	default:
		return false
	}
}

// profileTypeAcceptsDevice reports whether an enabled device belongs in a
// profile of the given type.
func profileTypeAcceptsDevice(profileType string, device asc.DeviceAttributes, includeMac bool) bool {
	class := asc.DeviceClass(strings.ToUpper(strings.TrimSpace(string(device.DeviceClass))))
	switch strings.ToUpper(strings.TrimSpace(profileType)) {
	case "IOS_APP_DEVELOPMENT", "IOS_APP_ADHOC":
		switch class {
		case asc.DeviceClassIPhone, asc.DeviceClassIPad, asc.DeviceClassIPod, asc.DeviceClassAppleWatch, "APPLE_VISION_PRO":
			return true
		case asc.DeviceClassMac:
			return includeMac && appleSiliconMacUDID.MatchString(strings.TrimSpace(device.UDID))
		default:
			return false
		}
	case "TVOS_APP_DEVELOPMENT", "TVOS_APP_ADHOC":
		return class == asc.DeviceClassAppleTV
	case "MAC_APP_DEVELOPMENT", "MAC_CATALYST_APP_DEVELOPMENT":
		return class == asc.DeviceClassMac
	default:
		return false
	}
}

// listEnabledProfileDeviceIDs returns the sorted IDs of every enabled device
// that belongs in a profile of the given type.
func listEnabledProfileDeviceIDs(ctx context.Context, client *asc.Client, profileType string, includeMac bool) ([]string, error) {
	ids := []string{}
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		options := []asc.DevicesOption{asc.NextURL[asc.DevicesOption](next)}
		if next == "" {
			options = append(options, asc.WithDevicesFilterStatuses([]string{string(asc.DeviceStatusEnabled)}), asc.Limit[asc.DevicesOption](200))
		}
		response, err := client.GetDevices(ctx, options...)
		if err != nil {
			return nil, fmt.Errorf("list enabled devices: %w", err)
		}
		for _, device := range response.Data {
			if device.Attributes.Status != "" && device.Attributes.Status != asc.DeviceStatusEnabled {
				continue
			}
			if profileTypeAcceptsDevice(profileType, device.Attributes, includeMac) {
				ids = append(ids, strings.TrimSpace(device.ID))
			}
		}
		if strings.TrimSpace(response.Links.Next) == "" {
			break
		}
		if err := nextGuard.Check(page+1, response.Links.Next); err != nil {
			return nil, fmt.Errorf("list enabled devices: %w", err)
		}
		page++
		next = response.Links.Next
	}
	ids = uniqueSortedSigningSyncStrings(ids)
	if len(ids) == 0 {
		return nil, fmt.Errorf("no enabled devices match %s profiles; register a device or pass --device", strings.ToUpper(strings.TrimSpace(profileType)))
	}
	return ids, nil
}

// checkProfileDeviceIDs reads explicitly requested devices so that an ID App
// Store Connect would refuse is reported before a profile is replaced.
func checkProfileDeviceIDs(ctx context.Context, client *asc.Client, profileType string, ids []string) error {
	found := make(map[string]asc.DeviceAttributes, len(ids))
	for batch := range slices.Chunk(ids, 100) {
		response, err := client.GetDevices(ctx, asc.WithDevicesIDs(batch), asc.Limit[asc.DevicesOption](200))
		if err != nil {
			return fmt.Errorf("check --device: %w", err)
		}
		for _, device := range response.Data {
			found[strings.TrimSpace(device.ID)] = device.Attributes
		}
	}
	for _, id := range ids {
		device, ok := found[id]
		switch {
		case !ok:
			return fmt.Errorf("--device %s is not a registered device resource ID; list them with asc devices list --paginate", id)
		case device.Status == asc.DeviceStatusDisabled:
			return fmt.Errorf("--device %s is disabled", id)
		case isKnownDeviceClass(device.DeviceClass) && !profileTypeAcceptsDevice(profileType, device, true):
			return fmt.Errorf("--device %s (%s) cannot be part of a %s profile", id, device.DeviceClass, strings.ToUpper(strings.TrimSpace(profileType)))
		}
	}
	return nil
}

// isKnownDeviceClass keeps a class Apple adds later from being refused here.
func isKnownDeviceClass(class asc.DeviceClass) bool {
	switch class {
	case asc.DeviceClassIPhone, asc.DeviceClassIPad, asc.DeviceClassIPod, asc.DeviceClassAppleWatch, asc.DeviceClassAppleTV, asc.DeviceClassMac, "APPLE_VISION_PRO":
		return true
	default:
		return false
	}
}

// listProfileDevices returns every device a profile currently includes.
func listProfileDevices(ctx context.Context, client *asc.Client, profileID string) ([]asc.Resource[asc.DeviceAttributes], error) {
	var devices []asc.Resource[asc.DeviceAttributes]
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		options := []asc.ProfileDevicesOption{asc.NextURL[asc.ProfileDevicesOption](next)}
		if next == "" {
			options = append(options, asc.Limit[asc.ProfileDevicesOption](200))
		}
		response, err := client.GetProfileDevices(ctx, profileID, options...)
		if err != nil {
			return nil, fmt.Errorf("list devices for profile %s: %w", profileID, err)
		}
		devices = append(devices, response.Data...)
		if strings.TrimSpace(response.Links.Next) == "" {
			return devices, nil
		}
		if err := nextGuard.Check(page+1, response.Links.Next); err != nil {
			return nil, fmt.Errorf("list devices for profile %s: %w", profileID, err)
		}
		page++
		next = response.Links.Next
	}
}

func deviceResourceIDs(devices []asc.Resource[asc.DeviceAttributes], enabledOnly bool) []string {
	ids := make([]string, 0, len(devices))
	for _, device := range devices {
		if enabledOnly && device.Attributes.Status != "" && device.Attributes.Status != asc.DeviceStatusEnabled {
			continue
		}
		ids = append(ids, strings.TrimSpace(device.ID))
	}
	return uniqueSortedSigningSyncStrings(ids)
}

// diffDeviceIDs reports the device IDs a replacement adds and removes.
func diffDeviceIDs(current, desired []string) (added, removed []string) {
	currentSet := make(map[string]struct{}, len(current))
	for _, id := range current {
		currentSet[id] = struct{}{}
	}
	desiredSet := make(map[string]struct{}, len(desired))
	for _, id := range desired {
		desiredSet[id] = struct{}{}
		if _, ok := currentSet[id]; !ok {
			added = append(added, id)
		}
	}
	for _, id := range current {
		if _, ok := desiredSet[id]; !ok {
			removed = append(removed, id)
		}
	}
	if len(added) > 0 {
		added = uniqueSortedSigningSyncStrings(added)
	}
	if len(removed) > 0 {
		removed = uniqueSortedSigningSyncStrings(removed)
	}
	return added, removed
}

// findLatestExpiredProfile returns the profile of the given type whose
// expiration date passed most recently, or nil when none has expired.
func findLatestExpiredProfile(ctx context.Context, client *asc.Client, bundleIDResourceID, profileType string, clock func() time.Time) (*asc.Resource[asc.ProfileAttributes], error) {
	now := clock()
	var selected *asc.Resource[asc.ProfileAttributes]
	var selectedExpiry string
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		profiles, err := client.GetBundleIDProfiles(ctx, bundleIDResourceID, asc.Limit[asc.BundleIDProfilesOption](200), asc.NextURL[asc.BundleIDProfilesOption](next))
		if err != nil {
			return nil, err
		}
		for index := range profiles.Data {
			profile := profiles.Data[index]
			if !strings.EqualFold(strings.TrimSpace(profile.Attributes.ProfileType), profileType) {
				continue
			}
			if !asc.ProfileExpirationPassed(profile.Attributes.ExpirationDate, now) {
				continue
			}
			expiry := normalizedProfileExpiry(profile.Attributes.ExpirationDate)
			if selected == nil || expiry > selectedExpiry || (expiry == selectedExpiry && profile.ID < selected.ID) {
				copyProfile := profile
				selected = &copyProfile
				selectedExpiry = expiry
			}
		}
		if strings.TrimSpace(profiles.Links.Next) == "" {
			return selected, nil
		}
		if err := nextGuard.Check(page+1, profiles.Links.Next); err != nil {
			return nil, err
		}
		page++
		next = profiles.Links.Next
	}
}

func normalizedProfileExpiry(value string) string {
	parsed, ok := parseProfileExpiry(value)
	if !ok {
		return ""
	}
	return parsed.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

// profileReplacement describes an existing profile that push replaces with a
// same-name profile.
type profileReplacement struct {
	Profile   asc.Resource[asc.ProfileAttributes]
	Lifecycle *asc.SigningSyncProfileLifecycle
	// Certificates, when set, are the certificates the replacement keeps,
	// including other developers' that this push does not publish.
	Certificates []asc.Resource[asc.CertificateAttributes]
	// Standby is the usable copy an interrupted replacement left behind.
	Standby *asc.Resource[asc.ProfileAttributes]
	// Leftovers are deleted together with the standby.
	Leftovers []asc.Resource[asc.ProfileAttributes]
}

// signingLifecycleReplacedProfileID returns the profile ID a lifecycle receipt
// replaced, when App Store Connect confirmed or may have applied its deletion.
func signingLifecycleReplacedProfileID(lifecycle *asc.SigningSyncProfileLifecycle) string {
	if lifecycle == nil || lifecycle.ReplacedProfileState == "" {
		return ""
	}
	return strings.TrimSpace(lifecycle.ReplacedProfileID)
}

// removeSupersededProfileArtifacts removes encrypted artifacts of a profile
// that push replaced, except the path the replacement was written to. An
// artifact is selected only by its authenticated profile resource ID, by the
// target-scoped batch path that embeds that ID, or by the UUID of an imported
// profile, so artifacts of other profiles are never touched.
func removeSupersededProfileArtifacts(store *signingpkg.GitStore, stored signingPushRepository, bundleID, profileType string, replaced []asc.Resource[asc.ProfileAttributes], keepPath string) ([]string, error) {
	selected, err := supersededProfileArtifacts(store, stored, bundleID, profileType, replaced, keepPath)
	if err != nil || len(selected) == 0 {
		return nil, err
	}
	if err := removeEncryptedSigningFiles(store, selected); err != nil {
		return nil, err
	}
	return selected, nil
}

func supersededProfileArtifacts(store *signingpkg.GitStore, stored signingPushRepository, bundleID, profileType string, replaced []asc.Resource[asc.ProfileAttributes], keepPath string) ([]string, error) {
	if store == nil || len(replaced) == 0 {
		return nil, nil
	}
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	keep := canonicalSigningPullPath(keepPath)
	var selected []string
	for _, file := range files {
		canonical := canonicalSigningPullPath(file)
		if canonical == keep || !strings.HasPrefix(canonical, "profiles/") {
			continue
		}
		metadata, fetched := stored[file]
		if !fetched {
			continue
		}
		if slices.ContainsFunc(replaced, func(profile asc.Resource[asc.ProfileAttributes]) bool {
			return metadata.storesProfile(canonical, bundleID, profileType, profile)
		}) {
			selected = append(selected, file)
		}
	}
	return selected, nil
}

func (stored signingStoredArtifact) storesProfile(canonical, bundleID, profileType string, profile asc.Resource[asc.ProfileAttributes]) bool {
	profileID := strings.TrimSpace(profile.ID)
	if profileID == "" {
		return false
	}
	if stored.Kind == signingProfileArtifactKind {
		return stored.ProfileResourceID == profileID && strings.EqualFold(stored.ProfileType, profileType)
	}
	if stored.Version != 0 {
		return false
	}
	batchPath := canonicalSigningPullPath(signingSyncBatchProfilePath(bundleID, profileType, profileID))
	batchLegacyPath := strings.TrimSuffix(batchPath, filepath.Ext(batchPath)) + ".mobileprovision"
	return canonical == batchPath || canonical == batchLegacyPath || sameProfileUUID(stored.importedProfileUUID, profile.Attributes.UUID)
}

func sameProfileUUID(first, second string) bool {
	normalizedFirst, firstErr := normalizeIdentityProfileUUID(first)
	normalizedSecond, secondErr := normalizeIdentityProfileUUID(second)
	return firstErr == nil && secondErr == nil && normalizedFirst != "" && normalizedFirst == normalizedSecond
}

// removeEncryptedSigningFiles deletes encrypted artifacts from the local
// working tree through the store's anchored root. Publication stages the
// deletions together with any other change in one commit.
func removeEncryptedSigningFiles(store *signingpkg.GitStore, relPaths []string) error {
	if len(relPaths) == 0 {
		return nil
	}
	root, err := rootfs.New(store.LocalDir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.OpenRoot()
	if err != nil {
		return err
	}
	defer opened.Close()
	for _, relPath := range relPaths {
		if err := signingpkg.ValidateEncryptedRepositoryPaths([]string{relPath}); err != nil {
			return err
		}
		if err := opened.Remove(filepath.FromSlash(relPath) + ".enc"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", relPath, err)
		}
	}
	return nil
}

func parseProfileExpiry(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

// validateSigningSyncLifecycleFlags rejects lifecycle flag combinations
// before any secret read, client creation, or network request.
func validateSigningSyncLifecycleFlags(d *shared.Deps, profileType, storageKind, deviceIDs string, renewExpired, forceForNewDevices, forceForNewCertificate, includeMac bool) error {
	if forceForNewDevices && forceForNewCertificate {
		return d.InvalidUsageError("--force-for-new-devices cannot be combined with --force-for-new-certificate; run them separately")
	}
	if forceForNewDevices && !isDeviceProfileType(profileType) {
		return d.InvalidUsageErrorf("--force-for-new-devices requires a development or ad hoc profile type; %s profiles have no device list", profileType)
	}
	if includeMac && !forceForNewDevices {
		return d.UsageError("--include-mac-in-profiles requires --force-for-new-devices")
	}
	if includeMac && !supportsMacDeviceInclusion(profileType) {
		return d.UsageError("--include-mac-in-profiles supports only IOS_APP_DEVELOPMENT and IOS_APP_ADHOC profiles")
	}
	if includeMac && strings.TrimSpace(deviceIDs) != "" {
		return d.InvalidUsageError("--include-mac-in-profiles cannot be combined with --device; list Mac device IDs in --device instead")
	}
	if (renewExpired || forceForNewDevices || forceForNewCertificate) && storageKind != signingSyncStorageGit {
		return d.MissingUsageErrorf("--renew-expired, --force-for-new-devices, and --force-for-new-certificate require --storage %s so replaced profiles can be removed from the store", signingSyncStorageGit)
	}
	return nil
}

// reportSigningProfileLifecycle prints a one-line diagnostic for a profile
// that push kept or replaced because of a lifecycle flag.
func reportSigningProfileLifecycle(d *shared.Deps, bundleID string, lifecycle *asc.SigningSyncProfileLifecycle) {
	if lifecycle == nil {
		return
	}
	switch lifecycle.Action {
	case asc.SigningSyncLifecycleRenewed:
		fmt.Fprintf(d.IO.ErrOut, "Renewed expired profile %s for %s as %s\n", lifecycle.ReplacedProfileID, bundleID, lifecycle.ProfileID)
	case asc.SigningSyncLifecycleCertificateReplaced:
		fmt.Fprintf(d.IO.ErrOut, "Replaced profile %s for %s with %s, which has the new certificate\n", lifecycle.ReplacedProfileID, bundleID, lifecycle.ProfileID)
	case asc.SigningSyncLifecycleDevicesRefreshed:
		fmt.Fprintf(d.IO.ErrOut, "Recreated profile %s for %s as %s (%d device(s) added, %d removed)\n", lifecycle.ReplacedProfileID, bundleID, lifecycle.ProfileID, len(lifecycle.DevicesAdded), len(lifecycle.DevicesRemoved))
	}
}

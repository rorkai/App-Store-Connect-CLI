package artifacts

import (
	"archive/zip"
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/infoplist"
)

// maxIPABundlePlistBytes bounds the Info.plist and provisioning profile bytes
// InspectIPABundles expands across every bundle of one archive.
const maxIPABundlePlistBytes = 64 << 20

// zipEncryptedFlag is the general purpose bit that marks an encrypted member.
const zipEncryptedFlag = 0x1

// IPABundleKind says what a bundle inside an IPA is.
type IPABundleKind string

const (
	IPABundleApp       IPABundleKind = "app"
	IPABundleExtension IPABundleKind = "extension"
	IPABundleAppClip   IPABundleKind = "appClip"
	IPABundleWatchApp  IPABundleKind = "watchApp"
)

// IPABundle is one bundle of an IPA with its decoded Info.plist.
type IPABundle struct {
	Kind IPABundleKind
	// Path is the bundle's path in the archive, such as Payload/Demo.app.
	Path string
	Info map[string]any
	// SupportsIPad reports whether UIDeviceFamily readably includes iPad.
	SupportsIPad bool
	// DeviceFamilyUnreadable reports a UIDeviceFamily that is present but
	// malformed.
	DeviceFamilyUnreadable bool
	// Profile is the embedded provisioning profile. It is nil when the bundle
	// has none, and empty when it cannot be read. Its ProfileType is empty when
	// the profile does not clearly state one.
	Profile *ProfileSummary
}

// InspectIPABundles decodes the Info.plist and provisioning profile of the
// top-level app, which is the first result, and of every app extension, App
// Clip, and watch app inside it, under the same archive bounds as InspectIPA.
// Nothing is extracted to disk.
func InspectIPABundles(source io.ReaderAt, size int64) ([]IPABundle, error) {
	scan, err := scanIPA(source, size)
	if err != nil {
		return nil, markInvalidArchive(err)
	}
	bundles, err := readIPABundles(scan)
	return bundles, markInvalidArchive(err)
}

func readIPABundles(scan ipaScan) ([]IPABundle, error) {
	appPath := strings.TrimSuffix(zipMemberName(scan.main.Name), "/Info.plist")
	type member struct {
		IPABundle
		file *zip.File
	}
	members := []member{{IPABundle{Kind: IPABundleApp, Path: appPath}, scan.main}}
	seen := make(map[string]struct{})
	profiles := make(map[string][]*zip.File)
	for _, file := range scan.reader.File {
		if file.Flags&zipEncryptedFlag != 0 {
			return nil, fmt.Errorf("IPA is encrypted: %q needs a password", file.Name)
		}
		if bundlePath, ok := strings.CutSuffix(zipMemberName(file.Name), "/embedded.mobileprovision"); ok {
			profiles[bundlePath] = append(profiles[bundlePath], file)
		}
		bundlePath, ok := strings.CutSuffix(zipMemberName(file.Name), "/Info.plist")
		if !ok || file.FileInfo().IsDir() {
			continue
		}
		kind, ok := nestedBundleKind(appPath, bundlePath)
		if !ok {
			continue
		}
		if _, duplicate := seen[bundlePath]; duplicate {
			return nil, fmt.Errorf("IPA has duplicate %s/Info.plist entries", bundlePath)
		}
		seen[bundlePath] = struct{}{}
		members = append(members, member{IPABundle{Kind: kind, Path: bundlePath}, file})
	}
	slices.SortFunc(members[1:], func(a, b member) int { return cmp.Compare(a.Path, b.Path) })

	bundles := make([]IPABundle, 0, len(members))
	remaining := maxIPABundlePlistBytes
	for _, member := range members {
		data, err := readZipPlistData(member.file)
		if err != nil {
			return nil, fmt.Errorf("read %s/Info.plist: %w", member.Path, err)
		}
		remaining -= len(data)
		files := profiles[member.Path]
		readable := len(files) == 1 && files[0].UncompressedSize64 <= maxPlistBytes
		if readable {
			remaining -= int(files[0].UncompressedSize64)
		}
		if remaining < 0 {
			return nil, fmt.Errorf("IPA bundles expand to more than %d bytes of Info.plist and provisioning profile data", maxIPABundlePlistBytes)
		}
		if err := infoplist.ValidateStructure(data); err != nil {
			return nil, fmt.Errorf("validate %s/Info.plist: %w", member.Path, err)
		}
		bundle := member.IPABundle
		if _, err := plist.Unmarshal(data, &bundle.Info); err != nil {
			return nil, fmt.Errorf("decode %s/Info.plist: %w", member.Path, err)
		}
		families, err := deviceFamilies(bundle.Info["UIDeviceFamily"])
		bundle.SupportsIPad = slices.Contains(families, 2)
		bundle.DeviceFamilyUnreadable = err != nil
		if len(files) > 0 {
			bundle.Profile = &ProfileSummary{}
		}
		if readable {
			if summary, entitlements, err := readEmbeddedProfile(files[0]); err == nil {
				if debuggable, ok := entitlements["get-task-allow"].(bool); summary.ProfileType == "app-store" && (!ok || debuggable) {
					summary.ProfileType = ""
				}
				bundle.Profile = summary
			}
		}
		bundles = append(bundles, bundle)
	}
	return bundles, nil
}

// nestedBundleKind classifies a bundle by where Xcode embeds it in the app.
func nestedBundleKind(appPath, bundlePath string) (IPABundleKind, bool) {
	inner, ok := strings.CutPrefix(bundlePath, appPath+"/")
	if !ok {
		return "", false
	}
	parts := strings.Split(inner, "/")
	if slices.ContainsFunc(parts, func(part string) bool { return part == "" || part == "." || part == ".." }) {
		return "", false
	}
	switch {
	case strings.HasSuffix(inner, ".appex"):
		return IPABundleExtension, true
	case len(parts) == 2 && strings.HasSuffix(inner, ".app") && parts[0] == "AppClips":
		return IPABundleAppClip, true
	case len(parts) == 2 && strings.HasSuffix(inner, ".app") && parts[0] == "Watch":
		return IPABundleWatchApp, true
	default:
		return "", false
	}
}

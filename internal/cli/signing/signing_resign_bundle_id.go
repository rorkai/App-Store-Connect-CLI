package signing

import (
	"context"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/infoplist"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	signingResignWatchCompanionKey = "WKCompanionAppBundleIdentifier"
	signingResignWatchAppKey       = "WKAppBundleIdentifier"
)

// sourceBundleID is the identifier the input signature was made for. It
// differs from BundleID only when --bundle-id maps the target to a new one.
func (target signingResignTarget) sourceBundleID() string {
	if target.SourceBundleID != "" {
		return target.SourceBundleID
	}
	return target.BundleID
}

// mapSigningResignBundleIDs plans a --bundle-id change without touching the
// tree: the main app gets newID, every nested target replaces the OLD. prefix
// with newID., and each target carries its rewritten Info.plist for
// prepareSigningResignTree to write once the whole plan is valid. Refusals
// are usage errors; cancellation and read failures are returned unchanged.
func mapSigningResignBundleIDs(ctx context.Context, tree rootfs.Root, archive signingResignArchive, newID string) (signingResignArchive, error) {
	if err := ctx.Err(); err != nil {
		return archive, err
	}
	if err := validateSigningResignBundleID(newID); err != nil {
		return archive, signingResignUsage(fmt.Errorf("--bundle-id %q is not a valid bundle identifier: %w", newID, err))
	}
	mainIndex := slices.IndexFunc(archive.Targets, func(target signingResignTarget) bool {
		return target.RelativePath == archive.MainPath
	})
	if mainIndex < 0 {
		return archive, fmt.Errorf("IPA main application target is missing")
	}
	oldID := archive.Targets[mainIndex].BundleID
	if strings.EqualFold(newID, oldID) {
		return archive, signingResignUsage(fmt.Errorf("--bundle-id %s equals the current bundle identifier %s", newID, oldID))
	}
	mapped := signingResignArchive{MainPath: archive.MainPath, Targets: slices.Clone(archive.Targets)}
	byPath := make(map[string]signingResignTarget, len(mapped.Targets))
	for index := range mapped.Targets {
		target := &mapped.Targets[index]
		if target.Kind == "app-clip" {
			return archive, signingResignUsage(fmt.Errorf("--bundle-id does not support App Clip targets; %s is an App Clip", target.BundleID))
		}
		targetID := newID
		if index != mainIndex {
			suffix, ok := strings.CutPrefix(target.BundleID, oldID+".")
			if !ok {
				return archive, signingResignUsage(fmt.Errorf("--bundle-id requires every nested bundle identifier to start with %s.; %s does not", oldID, target.BundleID))
			}
			targetID = newID + "." + suffix
		}
		if err := validateSigningResignBundleID(targetID); err != nil {
			return archive, signingResignUsage(fmt.Errorf("--bundle-id maps %s to an invalid bundle identifier %s: %w", target.BundleID, targetID, err))
		}
		target.SourceBundleID, target.BundleID = target.BundleID, targetID
		byPath[target.RelativePath] = *target
	}
	for index := range mapped.Targets {
		if err := ctx.Err(); err != nil {
			return archive, err
		}
		target := &mapped.Targets[index]
		data, err := planSigningResignInfoPlist(tree, *target, mapped.Targets[mainIndex], byPath)
		if err != nil {
			return archive, fmt.Errorf("target %s: %w", target.SourceBundleID, err)
		}
		target.InfoPlistData = data
	}
	return mapped, nil
}

// planSigningResignInfoPlist returns the target's Info.plist with the new
// identifier and watch keys, encoded in its original format. Other strings
// that merely contain the old identifier are deliberately left unchanged.
func planSigningResignInfoPlist(tree rootfs.Root, target, main signingResignTarget, byPath map[string]signingResignTarget) ([]byte, error) {
	info, format, err := readSigningResignInfoPlist(tree, target)
	if err != nil {
		return nil, err
	}
	if plistString(info["CFBundleIdentifier"]) != target.SourceBundleID {
		return nil, fmt.Errorf("bundle identifier in Info.plist changed during planning")
	}
	info["CFBundleIdentifier"] = target.BundleID
	if err := rewriteSigningResignWatchKey(info, signingResignWatchCompanionKey, main, true); err != nil {
		return nil, err
	}
	if extension, ok := info["NSExtension"].(map[string]any); ok {
		if attributes, ok := extension["NSExtensionAttributes"].(map[string]any); ok {
			watchApp, found := byPath[path.Dir(path.Dir(target.RelativePath))]
			found = found && watchApp.Kind == "watch-application"
			if err := rewriteSigningResignWatchKey(attributes, signingResignWatchAppKey, watchApp, found); err != nil {
				return nil, err
			}
		}
	}
	return encodeSigningResignInfoPlist(info, format)
}

// readSigningResignInfoPlist decodes the target's planned Info.plist, or the
// one in the tree when nothing has planned a change yet.
func readSigningResignInfoPlist(tree rootfs.Root, target signingResignTarget) (map[string]any, int, error) {
	data := target.InfoPlistData
	if data == nil {
		var err error
		data, err = tree.ReadFileLimited(filepath.FromSlash(path.Join(target.RelativePath, "Info.plist")), infoplist.MaxBytes)
		if err != nil {
			return nil, 0, fmt.Errorf("read Info.plist: %w", err)
		}
	}
	var info map[string]any
	format, err := plist.Unmarshal(data, &info)
	if err != nil {
		return nil, 0, fmt.Errorf("decode Info.plist")
	}
	return info, format, nil
}

// encodeSigningResignInfoPlist encodes info and reads the result back. The
// plist library cannot write every value it can read, such as a date in the
// year 4001 in a binary plist, so a value that would change is refused.
func encodeSigningResignInfoPlist(info map[string]any, format int) ([]byte, error) {
	encoded, err := plist.MarshalIndent(info, format, "\t")
	if err != nil {
		return nil, fmt.Errorf("encode Info.plist: %w", err)
	}
	var written map[string]any
	if _, err := plist.Unmarshal(encoded, &written); err != nil {
		return nil, fmt.Errorf("decode the new Info.plist")
	}
	for _, key := range slices.Sorted(maps.Keys(info)) {
		if !sameSigningResignPlistValue(info[key], written[key]) {
			return nil, signingResignUsage(fmt.Errorf("the Info.plist key %q cannot be written back unchanged; --bundle-id, --version, and --build-number do not support this IPA", validation.ShortIPAValue(key)))
		}
	}
	return encoded, nil
}

// sameSigningResignPlistValue compares decoded plist values. Rewriting a
// binary date can move it by less than a microsecond.
func sameSigningResignPlistValue(left, right any) bool {
	switch left := left.(type) {
	case map[string]any:
		right, ok := right.(map[string]any)
		return ok && maps.EqualFunc(left, right, sameSigningResignPlistValue)
	case []any:
		right, ok := right.([]any)
		return ok && slices.EqualFunc(left, right, sameSigningResignPlistValue)
	case time.Time:
		right, ok := right.(time.Time)
		return ok && left.Sub(right).Abs() < time.Millisecond
	default:
		return reflect.DeepEqual(left, right)
	}
}

// rewriteSigningResignWatchKey points a watch key at owner's new identifier
// only when it currently names owner's old identifier exactly.
func rewriteSigningResignWatchKey(values map[string]any, key string, owner signingResignTarget, found bool) error {
	value, exists := values[key]
	if !exists {
		return nil
	}
	text, _ := value.(string)
	if !found || text != owner.SourceBundleID {
		return signingResignUsage(fmt.Errorf("--bundle-id cannot rewrite Info.plist %s %q: it does not name the bundle identifier of the app it belongs to", key, text))
	}
	values[key] = owner.BundleID
	return nil
}

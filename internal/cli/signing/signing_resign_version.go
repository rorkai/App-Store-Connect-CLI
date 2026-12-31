package signing

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// setSigningResignVersions plans a --version or --build-number change without
// touching the tree. Every target gets the same numbers, on top of an
// Info.plist that --bundle-id already planned. An empty value keeps that key.
func setSigningResignVersions(ctx context.Context, tree rootfs.Root, archive signingResignArchive, version, buildNumber string) (signingResignArchive, error) {
	planned := signingResignArchive{MainPath: archive.MainPath, Targets: slices.Clone(archive.Targets)}
	for index := range planned.Targets {
		if err := ctx.Err(); err != nil {
			return archive, err
		}
		target := &planned.Targets[index]
		info, format, err := readSigningResignInfoPlist(tree, *target)
		if err != nil {
			return archive, fmt.Errorf("target %s: %w", target.BundleID, err)
		}
		if version != "" {
			target.SourceVersion = signingResignVersionText(info["CFBundleShortVersionString"])
			target.Version = version
			info["CFBundleShortVersionString"] = version
		}
		if buildNumber != "" {
			target.SourceBuildNumber = signingResignVersionText(info["CFBundleVersion"])
			target.BuildNumber = buildNumber
			info["CFBundleVersion"] = buildNumber
		}
		target.InfoPlistData, err = plist.MarshalIndent(info, format, "\t")
		if err != nil {
			return archive, fmt.Errorf("target %s: encode Info.plist: %w", target.BundleID, err)
		}
	}
	return planned, nil
}

// signingResignVersionText renders a source value for the receipt. The IPA
// controls its type and length.
func signingResignVersionText(value any) string {
	switch value.(type) {
	case string, int64, uint64, float64:
		return validation.ShortIPAValue(strings.TrimSpace(fmt.Sprint(value)))
	default:
		return ""
	}
}

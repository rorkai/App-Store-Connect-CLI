package xcode

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/infoplist"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
	"howett.net/plist"
)

type bundleInfo struct {
	BundleID    string
	Version     string
	BuildNumber string
	Platform    string
	DisplayName string
}

func readArchiveBundleInfo(archivePath string) (bundleInfo, error) {
	archiveRoot, err := os.OpenRoot(archivePath)
	if err != nil {
		return bundleInfo{}, fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = archiveRoot.Close() }()
	data, err := readRegularFileFromRoot(archiveRoot, "Info.plist")
	if err != nil {
		return bundleInfo{}, fmt.Errorf("read archive Info.plist: %w", err)
	}
	var payload map[string]any
	if _, err := plist.Unmarshal(data, &payload); err != nil {
		return bundleInfo{}, fmt.Errorf("decode archive Info.plist: %w", err)
	}
	appProps, _ := payload["ApplicationProperties"].(map[string]any)
	info := bundleInfo{
		BundleID:    coercePlistValueToString(appProps["CFBundleIdentifier"]),
		Version:     coercePlistValueToString(appProps["CFBundleShortVersionString"]),
		BuildNumber: coercePlistValueToString(appProps["CFBundleVersion"]),
	}
	if appInfo, err := readArchivedAppInfoPlistFromRoot(archiveRoot, appProps); err == nil {
		info.Platform = inferAppStorePlatformFromPlist(appInfo)
		info.DisplayName = bundleDisplayName(appInfo)
	}
	return info, nil
}

func readIPABundleInfo(ipaPath string) (bundleInfo, error) {
	reader, err := zip.OpenReader(ipaPath)
	if err != nil {
		return bundleInfo{}, fmt.Errorf("open IPA: %w", err)
	}
	defer reader.Close()

	return readIPABundleInfoFromZipFiles(reader.File)
}

func readIPABundleInfoFromZipFiles(files []*zip.File) (bundleInfo, error) {
	for _, file := range files {
		if file.FileInfo().IsDir() {
			continue
		}
		if !isTopLevelAppInfoPlist(file.Name) {
			continue
		}
		return readBundleInfoFromZip(file)
	}
	return bundleInfo{}, fmt.Errorf("missing Info.plist in IPA")
}

func isTopLevelAppInfoPlist(name string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(name))
	if !strings.HasPrefix(cleaned, "Payload/") || !strings.HasSuffix(cleaned, "/Info.plist") {
		return false
	}
	dir := filepath.ToSlash(filepath.Dir(cleaned))
	if !strings.HasSuffix(dir, ".app") {
		return false
	}
	return filepath.ToSlash(filepath.Dir(dir)) == "Payload"
}

func readBundleInfoFromZip(file *zip.File) (bundleInfo, error) {
	if err := infoplist.CheckDeclaredSize(file.UncompressedSize64); err != nil {
		return bundleInfo{}, fmt.Errorf("read Info.plist: %w", err)
	}

	reader, err := file.Open()
	if err != nil {
		return bundleInfo{}, fmt.Errorf("open Info.plist: %w", err)
	}
	defer reader.Close()

	data, err := infoplist.ReadBounded(reader)
	if err != nil {
		return bundleInfo{}, fmt.Errorf("read Info.plist: %w", err)
	}
	if err := infoplist.ValidateStructure(data); err != nil {
		return bundleInfo{}, fmt.Errorf("decode Info.plist: %w", err)
	}
	var payload map[string]any
	if _, err := plist.Unmarshal(data, &payload); err != nil {
		return bundleInfo{}, fmt.Errorf("decode Info.plist: %w", err)
	}
	return bundleInfo{
		BundleID:    coercePlistValueToString(payload["CFBundleIdentifier"]),
		Version:     coercePlistValueToString(payload["CFBundleShortVersionString"]),
		BuildNumber: coercePlistValueToString(payload["CFBundleVersion"]),
		Platform:    inferAppStorePlatformFromPlist(payload),
		DisplayName: bundleDisplayName(payload),
	}, nil
}

func bundleDisplayName(payload map[string]any) string {
	if name := coercePlistValueToString(payload["CFBundleDisplayName"]); name != "" {
		return name
	}
	return coercePlistValueToString(payload["CFBundleName"])
}

func readArchivedAppInfoPlistFromRoot(archiveRoot *os.Root, appProps map[string]any) (map[string]any, error) {
	applicationPath := coercePlistValueToString(appProps["ApplicationPath"])
	if strings.TrimSpace(applicationPath) == "" {
		return nil, fmt.Errorf("archive Info.plist missing ApplicationPath")
	}

	relativeApplicationPath := filepath.Clean(filepath.FromSlash(applicationPath))
	if filepath.IsAbs(relativeApplicationPath) || relativeApplicationPath == ".." || strings.HasPrefix(relativeApplicationPath, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("archive Info.plist contains unsafe ApplicationPath %q", applicationPath)
	}
	productsRoot, err := archiveRoot.OpenRoot("Products")
	if err != nil {
		return nil, fmt.Errorf("open archive Products directory: %w", err)
	}
	defer func() { _ = productsRoot.Close() }()
	appRoot, err := productsRoot.OpenRoot(relativeApplicationPath)
	if err != nil {
		return nil, fmt.Errorf("open archived app bundle: %w", err)
	}
	defer func() { _ = appRoot.Close() }()

	candidatePaths := []string{"Info.plist"}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(relativeApplicationPath)), ".app") {
		candidatePaths = append(candidatePaths, filepath.Join("Contents", "Info.plist"))
	}

	var (
		data    []byte
		lastErr error
	)
	for _, candidatePath := range candidatePaths {
		data, lastErr = readRegularFileFromRoot(appRoot, candidatePath)
		if lastErr == nil {
			break
		}
		if !errors.Is(lastErr, os.ErrNotExist) {
			return nil, fmt.Errorf("read archived app Info.plist: %w", lastErr)
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("read archived app Info.plist: %w", lastErr)
	}
	var payload map[string]any
	if _, err := plist.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decode archived app Info.plist: %w", err)
	}
	return payload, nil
}

func readRegularFileFromRoot(root *os.Root, name string) ([]byte, error) {
	file, err := secureopen.OpenExistingNoFollowInRoot(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("metadata path must be a regular file: %s", name)
	}
	if info.Size() < 0 {
		return nil, fmt.Errorf("metadata path has an invalid size: %s", name)
	}
	if err := infoplist.CheckDeclaredSize(uint64(info.Size())); err != nil {
		return nil, err
	}
	return infoplist.ReadBounded(file)
}

func inferAppStorePlatformFromPlist(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if platform := mapXcodePlatformToAppStorePlatform(coercePlistValueToString(payload["DTPlatformName"])); platform != "" {
		return platform
	}
	if platform := mapXcodePlatformToAppStorePlatform(firstPlistString(payload["CFBundleSupportedPlatforms"])); platform != "" {
		return platform
	}
	return ""
}

func firstPlistString(value any) string {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if text := coercePlistValueToString(item); text != "" {
				return text
			}
		}
	case []string:
		for _, item := range v {
			if text := strings.TrimSpace(item); text != "" {
				return text
			}
		}
	}
	return ""
}

func mapXcodePlatformToAppStorePlatform(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "iphoneos", "iphonesimulator":
		return "IOS"
	case "watchos", "watchsimulator":
		return "IOS"
	case "appletvos", "appletvsimulator":
		return "TV_OS"
	case "xros", "xrsimulator":
		return "VISION_OS"
	case "macosx":
		return "MAC_OS"
	default:
		return ""
	}
}

func coercePlistValueToString(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case []byte:
		return strings.TrimSpace(string(v))
	case int, int8, int16, int32, int64:
		return fmt.Sprint(v)
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(v)
	case float32, float64:
		return strings.TrimSpace(fmt.Sprint(v))
	case fmt.Stringer:
		return strings.TrimSpace(v.String())
	default:
		return ""
	}
}

package migrate

import (
	"slices"
	"sort"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type ImportMetadataDefaults struct {
	Version *asc.AppStoreVersionLocalizationAttributes `json:"version,omitempty"`
	AppInfo *asc.AppInfoLocalizationAttributes         `json:"appInfo,omitempty"`
	version preparedVersionLocalization
	appInfo preparedAppInfoLocalization
}

// appendDefaultTemplateDir adds the default directory as an entry of its own,
// so its files are also read and checked as a template.
func appendDefaultTemplateDir(localeDirs []fastlaneLocaleDir) []fastlaneLocaleDir {
	for _, entry := range localeDirs {
		if entry.Default {
			entry.Default = false
			entry.Locale = defaultMetadataDirName
			return append(localeDirs, entry)
		}
	}
	return localeDirs
}

func appendDefaultVersionLocales(local []preparedVersionLocalization, defaults *ImportMetadataDefaults, remote map[string]string) []preparedVersionLocalization {
	if defaults.Version == nil {
		return local
	}
	locales := make([]string, 0, len(remote))
	for locale := range remote {
		locales = append(locales, locale)
	}
	sort.Strings(locales)
	for _, locale := range locales {
		if locale == "" || slices.ContainsFunc(local, func(item preparedVersionLocalization) bool { return item.localization.Locale == locale }) {
			continue
		}
		value := defaults.version
		value.localization.Locale = locale
		value.localization.defaultFiles = versionLocalizationFiles(defaults.version.localization)
		value.attributes.Locale = locale
		local = append(local, value)
	}
	return local
}

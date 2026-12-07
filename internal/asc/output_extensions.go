package asc

// InstalledExtension is one asc-<name> executable asc can run.
type InstalledExtension struct {
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Vendor    string `json:"vendor,omitempty"`
	ShortHelp string `json:"shortHelp,omitempty"`
	Source    string `json:"source"`
	Path      string `json:"path"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
}

// ExtensionsListResult lists the extensions asc found.
type ExtensionsListResult struct {
	Extensions []InstalledExtension `json:"extensions"`
}

func extensionsListRows(result *ExtensionsListResult) ([]string, [][]string) {
	rows := make([][]string, 0, len(result.Extensions))
	for _, extension := range result.Extensions {
		detail := extension.ShortHelp
		if extension.Error != "" {
			detail = extension.Error
		}
		rows = append(rows, []string{extension.Name, extension.Version, extension.Status, extension.Source, compactWhitespace(extension.Path), compactWhitespace(detail)})
	}
	return []string{"Name", "Version", "Status", "Source", "Path", "Detail"}, rows
}

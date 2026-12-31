package asc

// BuildBetaDetailAttributes describes build beta detail attributes.
type BuildBetaDetailAttributes struct {
	AutoNotifyEnabled  bool   `json:"autoNotifyEnabled,omitempty"`
	InternalBuildState string `json:"internalBuildState,omitempty"`
	ExternalBuildState string `json:"externalBuildState,omitempty"`

	api apiAttributes
}

// AutoNotifyValue reports the auto-notify setting and whether the API supplied
// it, so an omitted attribute is not taken for an explicit false.
func (a BuildBetaDetailAttributes) AutoNotifyValue() (bool, bool) {
	raw, supplied := a.api.original["autoNotifyEnabled"]
	return a.AutoNotifyEnabled, a.AutoNotifyEnabled || supplied && string(raw) != "null"
}

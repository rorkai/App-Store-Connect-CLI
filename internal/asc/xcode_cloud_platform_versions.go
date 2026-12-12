package asc

import "encoding/json"

// CiVersionRelationship keeps an explicit empty list distinct from links alone.
type CiVersionRelationship struct {
	Data  []ResourceData  `json:"data,omitzero"`
	Links json.RawMessage `json:"links,omitempty"`
	Meta  json.RawMessage `json:"meta,omitempty"`
}

// CiTestDestinationKind represents the kind of test destination.
type CiTestDestinationKind string

// CiMacOsVersionRelationships describes relationships for a CI macOS version.
type CiMacOsVersionRelationships struct {
	XcodeVersions *CiVersionRelationship `json:"xcodeVersions,omitempty"`
}

// CiMacOsVersionResource represents a CI macOS version resource.
type CiMacOsVersionResource struct {
	Type          ResourceType                 `json:"type"`
	ID            string                       `json:"id"`
	Attributes    CiMacOsVersionAttributes     `json:"attributes"`
	Relationships *CiMacOsVersionRelationships `json:"relationships,omitempty"`
	Links         json.RawMessage              `json:"links,omitempty"`
}

// CiMacOsVersionsResponse is the response from CI macOS versions endpoints.
type CiMacOsVersionsResponse struct {
	Data     []CiMacOsVersionResource `json:"data"`
	Included []CiXcodeVersionResource `json:"included,omitempty"`
	Links    Links                    `json:"links"`
	Meta     json.RawMessage          `json:"meta,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *CiMacOsVersionsResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *CiMacOsVersionsResponse) GetData() any {
	return r.Data
}

// CiMacOsVersionResponse is the response from CI macOS version detail endpoints.
type CiMacOsVersionResponse struct {
	Data     CiMacOsVersionResource   `json:"data"`
	Included []CiXcodeVersionResource `json:"included,omitempty"`
	Links    Links                    `json:"links"`
}

// CiTestDestinationRuntime describes an available runtime for a test destination.
type CiTestDestinationRuntime struct {
	RuntimeName       string `json:"runtimeName,omitempty"`
	RuntimeIdentifier string `json:"runtimeIdentifier,omitempty"`
}

// CiTestDestination describes a test destination for an Xcode version.
type CiTestDestination struct {
	DeviceTypeName       string                     `json:"deviceTypeName,omitempty"`
	DeviceTypeIdentifier string                     `json:"deviceTypeIdentifier,omitempty"`
	AvailableRuntimes    []CiTestDestinationRuntime `json:"availableRuntimes,omitempty"`
	Kind                 CiTestDestinationKind      `json:"kind,omitempty"`
}

// CiXcodeVersionAttributes describes a CI Xcode version resource.
type CiXcodeVersionAttributes struct {
	Version          string              `json:"version,omitempty"`
	Name             string              `json:"name,omitempty"`
	TestDestinations []CiTestDestination `json:"testDestinations,omitempty"`
}

// CiXcodeVersionRelationships describes relationships for a CI Xcode version.
type CiXcodeVersionRelationships struct {
	MacOsVersions *CiVersionRelationship `json:"macOsVersions,omitempty"`
}

// CiXcodeVersionResource represents a CI Xcode version resource.
type CiXcodeVersionResource struct {
	Type          ResourceType                 `json:"type"`
	ID            string                       `json:"id"`
	Attributes    CiXcodeVersionAttributes     `json:"attributes"`
	Relationships *CiXcodeVersionRelationships `json:"relationships,omitempty"`
	Links         json.RawMessage              `json:"links,omitempty"`
}

// CiXcodeVersionsResponse is the response from CI Xcode versions endpoints.
type CiXcodeVersionsResponse struct {
	Data     []CiXcodeVersionResource `json:"data"`
	Included []CiMacOsVersionResource `json:"included,omitempty"`
	Links    Links                    `json:"links"`
	Meta     json.RawMessage          `json:"meta,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *CiXcodeVersionsResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *CiXcodeVersionsResponse) GetData() any {
	return r.Data
}

// CiXcodeVersionResponse is the response from CI Xcode version detail endpoints.
type CiXcodeVersionResponse struct {
	Data     CiXcodeVersionResource   `json:"data"`
	Included []CiMacOsVersionResource `json:"included,omitempty"`
	Links    Links                    `json:"links"`
}

package asc

// AppTagAttributes describes an app tag.
type AppTagAttributes struct {
	Name              string `json:"name,omitempty"`
	VisibleInAppStore bool   `json:"visibleInAppStore,omitempty"`

	api apiAttributes
}

// AppTagsResponse is the response from app tags endpoints.
type AppTagsResponse = Response[AppTagAttributes]

// AppTagTerritoriesLinkagesResponse is the response from app tag territory linkages endpoints.
type AppTagTerritoriesLinkagesResponse = LinkagesResponse

// AppAppTagsLinkagesResponse is the response from app app tag linkages endpoints.
type AppAppTagsLinkagesResponse = LinkagesResponse

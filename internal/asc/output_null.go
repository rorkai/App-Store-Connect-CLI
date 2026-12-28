package asc

// NullResponse is App Store Connect's answer for a related resource that does
// not exist: 200 with "data": null. It has no table rows.
type NullResponse struct {
	Data  *struct{} `json:"data"`
	Links Links     `json:"links"`
}

func registerNullResponseRenderer() {
	registerDirect(func(*NullResponse, func([]string, [][]string)) error { return nil })
}

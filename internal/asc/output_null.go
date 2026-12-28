package asc

// NullResponse is App Store Connect's answer for a related resource that does
// not exist: 200 with "data": null. Its table has no rows.
type NullResponse struct {
	Data  *struct{} `json:"data"`
	Links Links     `json:"links"`
}

func registerNullResponseRenderer() {
	registerDirect(func(_ *NullResponse, render func([]string, [][]string)) error {
		render([]string{"ID"}, nil)
		return nil
	})
}

package asc

import "io"

// NullResponse is App Store Connect's answer for a related resource that does
// not exist: 200 with "data": null. Its table has the headers of Resource, the
// decoded response, and no rows.
type NullResponse struct {
	Data     *struct{} `json:"data"`
	Links    Links     `json:"links"`
	Resource any       `json:"-"`
}

func registerNullResponseRenderer() {
	registerDirectTo(func(w io.Writer, v *NullResponse, render func([]string, [][]string)) error {
		if v.Resource == nil {
			render([]string{"ID"}, nil)
			return nil
		}
		return renderByRegistryTo(w, v.Resource, func(headers []string, _ [][]string) { render(headers, nil) })
	})
}

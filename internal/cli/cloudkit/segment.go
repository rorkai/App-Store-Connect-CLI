package cloudkit

import "fmt"

// validatePathSegmentFlag rejects flag values that would change the request path.
func validatePathSegmentFlag(flag, value string) error {
	if value == "." || value == ".." {
		return fmt.Errorf("--%s must not be %q or %q", flag, ".", "..")
	}
	return nil
}

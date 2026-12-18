package shared

import (
	"encoding/json"
	"net/http"
)

// RefuseBrowserRequest answers 403 and returns true when a local notification
// receiver gets a request from a web browser. Browsers send Origin on every
// POST; App Store servers send neither Origin nor Sec-Fetch-Site.
func RefuseBrowserRequest(w http.ResponseWriter, req *http.Request) bool {
	_, hasOrigin := req.Header["Origin"]
	site := req.Header.Get("Sec-Fetch-Site")
	if !hasOrigin && (site == "" || site == "none") {
		return false
	}
	body, _ := json.Marshal(map[string]string{"error": "browser requests are not accepted"})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(body)
	return true
}

package shared

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// LocalReceiverGuard refuses requests a web page in the operator's browser can
// send to a local notification receiver. App Store servers send neither an
// Origin nor a Sec-Fetch-Site header.
type LocalReceiverGuard struct {
	// LoopbackPort, when nonzero, also requires a loopback Host header with
	// this port, which refuses DNS-rebound requests.
	LoopbackPort int
}

// Refuse answers 403 and returns the reason when the request must be refused,
// or returns "" to let the caller handle it.
func (g LocalReceiverGuard) Refuse(w http.ResponseWriter, req *http.Request) string {
	reason := g.refusal(req)
	if reason != "" {
		body, _ := json.Marshal(map[string]string{"error": reason})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(body)
	}
	return reason
}

func (g LocalReceiverGuard) refusal(req *http.Request) string {
	if _, ok := req.Header["Origin"]; ok {
		return "browser requests are not accepted"
	}
	if site := req.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" {
		return "browser requests are not accepted"
	}
	if g.LoopbackPort != 0 && !isLoopbackHostHeader(req.Host, g.LoopbackPort) {
		return "Host header must name a loopback address"
	}
	return ""
}

func isLoopbackHostHeader(hostHeader string, port int) bool {
	host, portText, err := net.SplitHostPort(hostHeader)
	if err != nil {
		host, portText = strings.Trim(hostHeader, "[]"), "80"
	}
	if portText != strconv.Itoa(port) {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

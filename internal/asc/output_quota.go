package asc

import "strconv"

// RateLimitQuota is the last hourly request budget App Store Connect reported
// for one API key.
type RateLimitQuota struct {
	KeyID      string `json:"keyId"`
	Limit      int    `json:"limit"`
	Remaining  int    `json:"remaining"`
	ObservedAt string `json:"observedAt"`
	ResetsBy   string `json:"resetsBy"`
}

// RateLimitQuotaResult lists the recorded budget of every API key.
type RateLimitQuotaResult struct {
	Keys []RateLimitQuota `json:"keys"`
}

func rateLimitQuotaRows(result *RateLimitQuotaResult) ([]string, [][]string) {
	rows := make([][]string, 0, len(result.Keys))
	for _, key := range result.Keys {
		rows = append(rows, []string{key.KeyID, strconv.Itoa(key.Limit), strconv.Itoa(key.Remaining), key.ObservedAt, key.ResetsBy})
	}
	return []string{"Key ID", "Limit", "Remaining", "Observed At", "Resets By"}, rows
}

package signing

import (
	"strings"
	"testing"
)

func FuzzRedactRepoURL(f *testing.F) {
	f.Add("alice", "s3cr3tToken99", "github.com", "org/repo.git")
	f.Add("git", "ghp_1234567890", "gitlab.com", "team/certs.git")
	f.Add("user", "p@ss:word", "example.com", "certs")

	f.Fuzz(func(t *testing.T, user, secret, host, path string) {
		if len(secret) < 6 || strings.ContainsAny(secret, "\r\n\x00") {
			secret = "s3cr3tToken99"
		}
		if host == "" || strings.ContainsAny(host, "/@:?# \t\r\n") {
			host = "github.com"
		}
		if path == "" || strings.ContainsAny(path, "@:?# \t\r\n") {
			path = "org/repo.git"
		}
		if user == "" || strings.ContainsAny(user, "@/:?# \t\r\n") {
			user = "alice"
		}

		cases := []string{
			"https://" + user + ":" + secret + "@" + host + "/" + path + "?token=" + secret,
			user + ":" + secret + "@" + host + ":" + path + "?token=" + secret + "#" + secret,
			"ssh://" + user + ":" + secret + "@" + host + "/" + path,
		}
		for _, raw := range cases {
			got := RedactRepoURL(raw)
			if strings.Contains(got, secret) {
				t.Fatalf("RedactRepoURL(%q) leaked secret %q in %q", raw, secret, got)
			}
			if RedactRepoURL(got) != got {
				t.Fatalf("RedactRepoURL not idempotent: first=%q second=%q", got, RedactRepoURL(got))
			}
		}

		scpNoPass := "git@" + host + ":" + path
		if got := RedactRepoURL(scpNoPass); got != scpNoPass {
			t.Fatalf("RedactRepoURL(%q) = %q, want unchanged passwordless scp remote", scpNoPass, got)
		}
	})
}

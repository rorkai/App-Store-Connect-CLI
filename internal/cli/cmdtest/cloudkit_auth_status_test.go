package cmdtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestCloudKitAuthStatusReportsEveryCredentialAndExits3OnARejection(t *testing.T) {
	setupCloudKitServerKey(t)
	t.Setenv("CLOUDKIT_USER_TOKEN", "ck-user-secret")
	seedConsoleSession(t)
	t.Setenv("ASC_WEB_APPLE_ID", consoleTestAppleID)
	fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
		switch c.method + " " + c.path {
		case "GET api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/users/caller":
			if c.header.Get("X-Apple-CloudKit-Request-KeyID") != "ck-key-1" || c.header.Get("X-Apple-CloudKit-Request-SignatureV1") == "" {
				t.Errorf("users/caller was not signed with the key")
			}
			return http.StatusOK, `{"userRecordName":"_key_owner"}`
		case "GET " + ckUserDBPath + "PRIVATE/zones":
			return http.StatusOK, ckUserZonesBody
		case "GET /users/current/teams":
			return http.StatusOK, cloudKitOneTeamBody
		case "GET " + consoleContainerPath + "/environments/DEVELOPMENT/settings":
			return http.StatusUnauthorized, consoleUnauthenticated
		}
		t.Errorf("unexpected request %s %s", c.method, c.path)
		return http.StatusNotFound, `{}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--container", "iCloud.com.example.app", "--output", "json")
	if code != rootcmd.ExitAuth || !strings.Contains(stderr, "Apple rejected the consoleSession credentials") {
		t.Fatalf("exit %d, stderr %q, want exit 3 naming the rejected Console session", code, stderr)
	}
	if strings.Contains(stdout, "ck-user-secret") || strings.Contains(stdout, consoleTestCookie) {
		t.Fatalf("status printed a secret: %s", stdout)
	}
	var out struct {
		Credentials []struct {
			Type           string   `json:"type"`
			Accepted       *bool    `json:"accepted"`
			UserRecordName string   `json:"userRecordName"`
			AppleID        string   `json:"appleId"`
			Teams          []string `json:"teams"`
			Error          string   `json:"error"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out.Credentials) != 4 {
		t.Fatalf("status = %s (err %v), want four credentials", stdout, err)
	}
	user, key, session := out.Credentials[1], out.Credentials[2], out.Credentials[3]
	if user.UserRecordName != "_owner" || key.Type != "serverKey" || key.Accepted == nil || !*key.Accepted || key.UserRecordName != "_key_owner" {
		t.Fatalf("user = %+v, key = %+v, want both accepted with their user records", user, key)
	}
	if session.Type != "consoleSession" || session.AppleID != consoleTestAppleID || !slices.Equal(session.Teams, []string{"TEAM123"}) || session.Accepted == nil || *session.Accepted || !strings.Contains(session.Error, "console status") {
		t.Fatalf("session = %+v, want the account's teams and a rejected container read", session)
	}
}

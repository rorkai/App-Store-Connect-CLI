package cmdtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestCloudKitAuthStatusRejectsAConsoleSessionTheSetupCheckRefuses(t *testing.T) {
	isolateCloudKitEnv(t)
	dir := seedConsoleSession(t)
	t.Setenv("ASC_WEB_APPLE_ID", consoleTestAppleID)
	var requests []string
	fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
		requests = append(requests, c.method+" "+c.path)
		if c.method+" "+c.path == "GET /users/current/setup" {
			return 421, `{"code":421,"message":"user-authentication-required"}`
		}
		t.Errorf("unexpected request %s %s", c.method, c.path)
		return http.StatusNotFound, `{}`
	}}
	sum := sha256.Sum256([]byte(consoleTestAppleID))
	sessionPath := filepath.Join(dir, "session-"+hex.EncodeToString(sum[:])+".json")
	before, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--output", "json")
	if code != rootcmd.ExitAuth || !strings.Contains(stderr, "Apple rejected the consoleSession credentials") {
		t.Fatalf("exit %d, stderr %q, want exit 3 naming the rejected Console session", code, stderr)
	}
	if !slices.Equal(requests, []string{"GET /users/current/setup"}) {
		t.Fatalf("requests = %q, want only the session check", requests)
	}
	if !strings.Contains(stdout, `"accepted":false`) || !strings.Contains(stdout, "asc cloudkit console login") || strings.Contains(stdout, consoleTestCookie) {
		t.Fatalf("stdout = %s, want a rejected session with the sign-in hint", stdout)
	}
	if after, err := os.ReadFile(sessionPath); err != nil || string(after) != string(before) {
		t.Fatalf("cached session changed (%v), want no writes", err)
	}
}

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
		case "GET /users/current/setup":
			return http.StatusNoContent, ""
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
	if session.Type != "consoleSession" || session.AppleID != consoleTestAppleID || !slices.Equal(session.Teams, []string{"TEAM123"}) || session.Accepted == nil || *session.Accepted || !strings.Contains(session.Error, "asc cloudkit console login") {
		t.Fatalf("session = %+v, want the account's teams and a rejected container read", session)
	}
}

func TestCloudKitAuthStatusChecksTheContainerInTheGivenTeam(t *testing.T) {
	settings := strings.Replace(consoleContainerPath, "TEAM123", "TEAM456", 1) + "/environments/DEVELOPMENT/settings"
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	t.Setenv("ASC_WEB_APPLE_ID", consoleTestAppleID)
	fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
		switch c.method + " " + c.path {
		case "GET /users/current/setup":
			return http.StatusNoContent, ""
		case "GET /users/current/teams":
			return http.StatusOK, `{"teams":[{"teamId":"TEAM123"},{"teamId":"TEAM456"}]}`
		case "GET " + settings:
			return http.StatusOK, `{}`
		}
		t.Errorf("unexpected request %s %s", c.method, c.path)
		return http.StatusNotFound, `{}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--container", "iCloud.com.example.app", "--team-id", "TEAM456", "--output", "json")
	if !slices.ContainsFunc(fake.calls, func(c ckCall) bool { return c.path == settings }) {
		t.Fatalf("calls = %+v, want a settings request for TEAM456", fake.calls)
	}
	if code != rootcmd.ExitSuccess || !strings.Contains(stdout, `"accepted":true`) || strings.Contains(stdout, `"error"`) {
		t.Fatalf("exit %d, stdout %s, stderr %q, want the session accepted for the container", code, stdout, stderr)
	}
	if _, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--team-id", "TEAM123"); code != rootcmd.ExitUsage || !strings.Contains(stderr, "--team-id needs --container") {
		t.Fatalf("exit %d, stderr %q, want a usage error without --container", code, stderr)
	}
}

func TestCloudKitAuthStatusResolvesServerKeyIndependentlyFromFlagsAndEnv(t *testing.T) {
	setupCloudKitServerKey(t)
	keyPath := os.Getenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH")
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")

	fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
		if c.method+" "+c.path == "GET api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/users/caller" {
			if c.header.Get("X-Apple-CloudKit-Request-KeyID") != "flag-key-id" {
				t.Errorf("KeyID = %q, want flag-key-id", c.header.Get("X-Apple-CloudKit-Request-KeyID"))
			}
			return http.StatusOK, `{"userRecordName":"_flag_env_owner"}`
		}
		t.Errorf("unexpected request %s %s", c.method, c.path)
		return http.StatusNotFound, `{}`
	}}

	stdout, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--container", "iCloud.com.example.app", "--key-id", "flag-key-id", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit %d, stderr %q, want exit 0", code, stderr)
	}
	var out struct {
		Credentials []struct {
			Type           string `json:"type"`
			Configured     bool   `json:"configured"`
			Source         string `json:"source"`
			EnvVar         string `json:"envVar"`
			PrivateKeyPath string `json:"privateKeyPath"`
			Accepted       *bool  `json:"accepted"`
			UserRecordName string `json:"userRecordName"`
			Error          string `json:"error"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out.Credentials) != 4 {
		t.Fatalf("status = %s (err %v), want four credentials", stdout, err)
	}
	key := out.Credentials[2]
	if key.Type != "serverKey" || !key.Configured || key.Source != "flags, environment" || key.EnvVar != "ASC_CLOUDKIT_PRIVATE_KEY_PATH" || key.PrivateKeyPath != keyPath || key.Accepted == nil || !*key.Accepted || key.UserRecordName != "_flag_env_owner" || key.Error != "" {
		t.Fatalf("serverKey = %+v, want configured accepted key combining --key-id flag and env private key path", key)
	}
}

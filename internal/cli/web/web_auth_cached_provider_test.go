package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// resolveCachedSessionOnServerProvider resumes a session cached on provider
// 222 while Apple's olympus session reports serverProvider.
func resolveCachedSessionOnServerProvider(t *testing.T, email string, serverProvider int64, selection ...webcore.ProviderSelection) (*webcore.AuthSession, []int64, []string, string, error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
	t.Setenv("ASC_WEB_SESSION_CACHE_DIR", dir)
	sum := sha256.Sum256([]byte(email))
	raw, err := json.Marshal(map[string]any{
		"version":           1,
		"user_email":        email,
		"provider_id":       222,
		"developer_team_id": "TEAM222",
		"cookies": map[string]any{
			"https://appstoreconnect.apple.com": []map[string]any{{"name": "myacinfo", "value": "cookie"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session-"+hex.EncodeToString(sum[:])+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/olympus/v1/session" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return nil, errors.New("unexpected request")
		}
		body := fmt.Sprintf(`{"provider":{"providerId":%d},"availableProviders":[{"providerId":111},{"providerId":222}],"user":{"emailAddress":%q}}`, serverProvider, email)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}))

	var switches []int64
	var persisted []string
	origSelect, origPersist := selectWebProviderFn, persistWebSessionFn
	t.Cleanup(func() { selectWebProviderFn, persistWebSessionFn = origSelect, origPersist })
	selectWebProviderFn = func(_ context.Context, session *webcore.AuthSession, selection webcore.ProviderSelection) error {
		switches = append(switches, selection.ProviderID)
		session.ProviderID = selection.ProviderID
		return nil
	}
	persistWebSessionFn = func(session *webcore.AuthSession) error {
		persisted = append(persisted, fmt.Sprintf("%d/%s", session.ProviderID, session.DeveloperTeamID))
		return nil
	}

	d, _, _ := newWebTestDeps()
	var session *webcore.AuthSession
	if len(selection) > 0 {
		session, _, err = resolveSessionWithSelection(context.Background(), d, email, "", "", "", selection[0])
	} else {
		session, _, err = resolveSession(context.Background(), d, email, "", "")
	}
	var onDisk struct {
		ProviderID      int64  `json:"provider_id"`
		DeveloperTeamID string `json:"developer_team_id"`
	}
	if raw, readErr := os.ReadFile(path); readErr != nil || json.Unmarshal(raw, &onDisk) != nil {
		t.Fatalf("read cached session: %v", readErr)
	}
	return session, switches, persisted, fmt.Sprintf("%d/%s", onDisk.ProviderID, onDisk.DeveloperTeamID), err
}

func TestResolveSessionRestoresCachedProviderAfterResume(t *testing.T) {
	session, switches, persisted, _, err := resolveCachedSessionOnServerProvider(t, "provider-restore@example.com", 111)
	if err != nil {
		t.Fatalf("resolveSession() error = %v", err)
	}
	if len(switches) != 1 || switches[0] != 222 {
		t.Fatalf("provider switches = %v, want [222]", switches)
	}
	if session.ProviderID != 222 || session.DeveloperTeamID != "TEAM222" {
		t.Fatalf("session = %d/%q, want 222/TEAM222", session.ProviderID, session.DeveloperTeamID)
	}
	if len(persisted) != 1 || persisted[0] != "222/TEAM222" {
		t.Fatalf("persisted = %v, want [222/TEAM222]", persisted)
	}
}

func TestResolveSessionKeepsMatchingProviderAfterResume(t *testing.T) {
	session, switches, persisted, _, err := resolveCachedSessionOnServerProvider(t, "provider-match@example.com", 222)
	if err != nil {
		t.Fatalf("resolveSession() error = %v", err)
	}
	if len(switches) != 0 || len(persisted) != 0 {
		t.Fatalf("switches = %v, persisted = %d, want none", switches, len(persisted))
	}
	if session.ProviderID != 222 || session.DeveloperTeamID != "TEAM222" {
		t.Fatalf("session = %d/%q, want 222/TEAM222", session.ProviderID, session.DeveloperTeamID)
	}
}

func TestResolveSessionRefusesCachedProviderSwitchUnderReadOnly(t *testing.T) {
	t.Setenv("ASC_READ_ONLY", "1")
	_, switches, persisted, onDisk, err := resolveCachedSessionOnServerProvider(t, "provider-readonly@example.com", 111)
	refused, ok := errors.AsType[*webcore.ProviderSwitchRefusedError](err)
	if !ok || refused.RequestedProviderID != 222 || refused.CurrentProvider != "111" {
		t.Fatalf("resolveSession() error = %v, want a refused switch from 111 to 222", err)
	}
	if len(switches) != 0 || len(persisted) != 0 {
		t.Fatalf("switches = %v, persisted = %d, want none", switches, len(persisted))
	}
	if onDisk != "222/TEAM222" {
		t.Fatalf("cached session = %s, want 222/TEAM222", onDisk)
	}
}

func TestResolveSessionKeepsRequestedProviderUnderReadOnly(t *testing.T) {
	t.Setenv("ASC_READ_ONLY", "1")
	selection := webcore.ProviderSelection{ProviderID: 111, RefuseSwitchUnder: "ASC_READ_ONLY"}
	session, switches, _, onDisk, err := resolveCachedSessionOnServerProvider(t, "provider-requested@example.com", 111, selection)
	if err != nil {
		t.Fatalf("resolveSessionWithSelection() error = %v", err)
	}
	if len(switches) != 0 || session.ProviderID != 111 {
		t.Fatalf("switches = %v, provider = %d, want no switch on 111", switches, session.ProviderID)
	}
	if onDisk != "222/TEAM222" {
		t.Fatalf("cached session = %s, want 222/TEAM222", onDisk)
	}
}

func TestRefusedProviderSelectionKeepsTheSavedProvider(t *testing.T) {
	for name, refusal := range map[string]error{
		"read-only":        &webcore.ProviderSwitchRefusedError{Setting: "ASC_READ_ONLY", RequestedProviderID: 222},
		"unknown provider": webcore.ErrInvalidProviderSelection,
	} {
		t.Run(name, func(t *testing.T) {
			selection := webcore.ProviderSelection{ProviderID: 222, RefuseSwitchUnder: "ASC_READ_ONLY"}
			session, _, _, _, err := resolveCachedSessionOnServerProvider(t, "provider-refused@example.com", 111, selection)
			if err != nil {
				t.Fatal(err)
			}
			selectWebProviderFn = func(context.Context, *webcore.AuthSession, webcore.ProviderSelection) error { return refusal }
			var saved []string
			persistWebSessionFn = func(session *webcore.AuthSession) error {
				saved = append(saved, fmt.Sprintf("%d/%s", session.ProviderID, session.DeveloperTeamID))
				return nil
			}
			d, _, _ := newWebTestDeps()
			if err := selectResolvedWebSessionProviderWith(context.Background(), d, session, selection); !errors.Is(err, refusal) {
				t.Fatalf("err = %v, want the refusal", err)
			}
			if len(saved) != 1 || saved[0] != "222/TEAM222" {
				t.Fatalf("saved = %v, want [222/TEAM222]", saved)
			}
		})
	}
}

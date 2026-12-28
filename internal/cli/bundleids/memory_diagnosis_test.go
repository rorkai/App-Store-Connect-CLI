package bundleids

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestReconcilePortalCapabilities(t *testing.T) {
	for _, item := range []struct{ key, capability string }{
		{"com.apple.developer.kernel.increased-memory-limit", "INCREASED_MEMORY_LIMIT"},
		{"com.apple.developer.kernel.increased-debugging-memory-limit", "INCREASED_MEMORY_LIMIT_DEBUGGING"},
		{"com.apple.developer.usernotifications.time-sensitive", "USERNOTIFICATIONS_TIMESENSITIVE"},
	} {
		for _, mode := range []string{"plan", "plan ignore-unknown", "apply", "apply ignore-unknown", "apply when enabled"} {
			t.Run(item.capability+"/"+mode, func(t *testing.T) {
				enabled := mode == "apply when enabled"
				writes := 0
				client := newReconcileClient(t, func(req *http.Request) *http.Response {
					if req.Method != http.MethodGet {
						writes++
						return reconcileJSON(201, `{"data":{"type":"bundleIdCapabilities","id":"push-1"}}`)
					}
					switch req.URL.Path {
					case "/v1/bundleIds/bundle-1":
						return reconcileJSON(200, `{"data":{"type":"bundleIds","id":"bundle-1"}}`)
					case "/v1/bundleIds/bundle-1/bundleIdCapabilities":
						if enabled {
							return reconcileJSON(200, `{"data":[{"type":"bundleIdCapabilities","id":"portal-1","attributes":{"capabilityType":"`+item.capability+`"}}]}`)
						}
						return reconcileJSON(200, `{"data":[]}`)
					default:
						t.Fatalf("unexpected read %s", req.URL.Path)
						return nil
					}
				})
				d, out, errOut := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
				path := writeEntitlements(t, map[string]any{item.key: true, "aps-environment": "development"})
				apply := strings.HasPrefix(mode, "apply")
				ignore := strings.HasSuffix(mode, "ignore-unknown")
				name := "plan"
				if apply {
					name = "apply"
				}
				args := []string{"--bundle", "bundle-1", "--entitlements", path, "--output", "json"}
				if apply {
					args = append(args, "--confirm")
				}
				if ignore {
					args = append(args, "--ignore-unknown")
				}
				err := capabilityReconcileCommand(d, name, apply).ParseAndRun(context.Background(), args)
				if apply && !enabled && !ignore {
					if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
						t.Fatalf("apply error=%v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				var result struct {
					Actions []asc.CapabilityReconcileAction `json:"actions"`
				}
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				wantAction, wantWrites := "needsWebSession", 0
				if enabled {
					wantAction = "keep"
				} else if ignore {
					wantAction = "ignored"
				}
				if enabled || (apply && ignore) {
					wantWrites = 1
				}
				if named := strings.Contains(errOut.String(), "skipped"); named != (apply && ignore) || (named && !strings.Contains(errOut.String(), item.capability)) {
					t.Fatalf("stderr = %q, want the skipped capability named only by apply --ignore-unknown", errOut)
				}
				found := false
				for _, action := range result.Actions {
					if action.Capability != item.capability {
						continue
					}
					if found || action.Action != wantAction || action.Entitlement != item.key || strings.Contains(action.Command, "--capability "+item.capability+" ") == enabled {
						t.Fatalf("actions = %+v, want one %s for %s", result.Actions, wantAction, item.capability)
					}
					found = true
				}
				if !found || writes != wantWrites {
					t.Fatalf("found=%v writes=%d receipt=%s", found, writes, out)
				}
			})
		}
	}
}

func TestReconcileAcceptsFamilyControlsDistribution(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	desired, err := readDesiredEntitlements(d, writeEntitlements(t, map[string]any{"com.apple.developer.family-controls": true}), false)
	if err != nil {
		t.Fatal(err)
	}
	plan := buildCapabilityReconcilePlan("bundle-1", desired, []asc.Resource[asc.BundleIDCapabilityAttributes]{{
		ID: "family-1", Attributes: asc.BundleIDCapabilityAttributes{CapabilityType: "FAMILY_CONTROLS_DISTRIBUTION"},
	}}, false)
	if len(plan.Actions) != 1 || plan.Actions[0].Action != "keep" || plan.Actions[0].CapabilityID != "family-1" {
		t.Fatalf("actions = %+v, want one keep", plan.Actions)
	}
}

func TestReconcileNeverRemovesCapabilityWithUnknownValue(t *testing.T) {
	const access = "com.apple.developer.healthkit.access"
	for _, test := range []struct {
		name       string
		values     []string
		wantAction string
	}{
		{"known and unknown value", []string{"health-records", "unrecognized"}, "keep"},
		{"only an unknown value", []string{"unrecognized"}, "unmanaged"},
	} {
		for _, mode := range []string{"plan", "apply"} {
			t.Run(test.name+"/"+mode, func(t *testing.T) {
				var removed []string
				client := newReconcileClient(t, func(req *http.Request) *http.Response {
					if req.Method == http.MethodDelete {
						removed = append(removed, req.URL.Path)
						return &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}, Body: http.NoBody}
					}
					if strings.HasSuffix(req.URL.Path, "/bundleIdCapabilities") {
						return reconcileJSON(200, `{"data":[{"type":"bundleIdCapabilities","id":"health-1","attributes":{"capabilityType":"HEALTHKIT"}},{"type":"bundleIdCapabilities","id":"push-1","attributes":{"capabilityType":"PUSH_NOTIFICATIONS"}}]}`)
					}
					return reconcileJSON(200, `{"data":{"type":"bundleIds","id":"bundle-1"}}`)
				})
				d, out, _ := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
				args := []string{"--bundle", "bundle-1", "--entitlements", writeEntitlements(t, map[string]any{access: test.values}), "--ignore-unknown", "--allow-remove", "--output", "json"}
				wantRemoved := ""
				if mode == "apply" {
					args = append(args, "--confirm")
					wantRemoved = "/v1/bundleIdCapabilities/push-1"
				}
				if err := capabilityReconcileCommand(d, mode, mode == "apply").ParseAndRun(context.Background(), args); err != nil {
					t.Fatal(err)
				}
				var plan asc.CapabilityReconcilePlan
				if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
					t.Fatal(err)
				}
				actions := map[string]string{}
				for _, action := range plan.Actions {
					actions[action.Capability] = action.Action
				}
				if actions["HEALTHKIT"] != test.wantAction || actions["PUSH_NOTIFICATIONS"] != "remove" || actions[""] != "ignored" {
					t.Fatalf("actions = %+v, want HEALTHKIT %s, push removed and the entitlement reported as ignored", plan.Actions, test.wantAction)
				}
				if got := strings.Join(removed, ","); got != wantRemoved {
					t.Fatalf("removed %q, want %q", got, wantRemoved)
				}
			})
		}
	}
}

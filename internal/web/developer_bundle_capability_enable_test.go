package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestEnableDeveloperBundleIDCapabilityUsesMetadataAndVerifiesSave(t *testing.T) {
	enabled := true
	settings := []BundleIDCapabilitySetting{{Key: "DATA_PROTECTION_PERMISSION_LEVEL", Options: []BundleIDCapabilityOption{{Key: "COMPLETE_PROTECTION", Enabled: &enabled}}}}
	settingMetadata := `,"settings":[{"key":"DATA_PROTECTION_PERMISSION_LEVEL","minInstances":1,"allowedInstances":"SINGLE","options":[{"key":"COMPLETE_PROTECTION","enabledByDefault":true,"enabled":true}]}]`
	configuredDuplicate := strings.ReplaceAll(developerBundleResponseWithTwoPCCStates(false, true), "PRIVATE_CLOUD_COMPUTE", "DATA_PROTECTION")
	configuredDuplicate = strings.Replace(configuredDuplicate, `"enabled":true,"settings":[]`, `"enabled":true,"settings":[{"key":"DATA_PROTECTION_PERMISSION_LEVEL","options":[{"key":"COMPLETE_PROTECTION"}]}]`, 1)
	broadcastMetadata := `,"settings":[{"key":"PUSH_NOTIFICATION_FEATURES","minInstances":0,"allowedInstances":"MULTIPLE","options":[{"key":"PUSH_NOTIFICATION_FEATURE_BROADCAST"}]}]`
	broadcast := func(enabled bool) []BundleIDCapabilitySetting {
		return []BundleIDCapabilitySetting{{Key: "PUSH_NOTIFICATION_FEATURES", Options: []BundleIDCapabilityOption{{Key: "PUSH_NOTIFICATION_FEATURE_BROADCAST", Enabled: &enabled}}}}
	}
	// Developer Portal lists every relationship of a capability, also without links.
	unlinked := strings.ReplaceAll(developerBundleResponse(true), `"id":"PRIVATE_CLOUD_COMPUTE"}}}`, `"id":"PRIVATE_CLOUD_COMPUTE"}},"appGroups":{"data":[]},"cloudContainers":{"data":[]},"bundleId":{"links":{"related":"/bundleId"}}}`)
	unlinkedWithBroadcast := strings.Replace(unlinked, `"settings":[]`, `"settings":[{"key":"PUSH_NOTIFICATION_FEATURES","options":[{"key":"PUSH_NOTIFICATION_FEATURE_BROADCAST","properties":[null]}]}]`, 1)
	unlinkedWithoutSettings := strings.Replace(unlinked, `"settings":[]`, `"settings":null`, 1)
	associationMetadata := `,"associations":[{"relationshipName":"associatedBundleIds","relationshipType":"bundleIds","minInstances":1,"maxLimit":2,"allowedInstances":"MULTIPLE"}]`
	reorderedCurrent := `{"data":{"id":"bundle-1","type":"bundleIds","attributes":{"name":"Example","identifier":"com.example.app"},"relationships":{"bundleIdCapabilities":{"data":[{"type":"bundleIdCapabilities","id":"icloud-1"},{"type":"bundleIdCapabilities","id":"target-1"}]}}},"included":[{"type":"bundleIdCapabilities","id":"icloud-1","attributes":{"enabled":true,"settings":[{"key":"ICLOUD_VERSION"}]},"relationships":{"capability":{"data":{"type":"capabilities","id":"ICLOUD"}}}},{"type":"bundleIdCapabilities","id":"target-1","attributes":{"enabled":true,"settings":[]},"relationships":{"capability":{"data":{"type":"capabilities","id":"CARPLAY_PLAYABLE_CONTENT"}},"associatedBundleIds":{"data":[{"type":"bundleIds","id":"related-1"},{"type":"bundleIds","id":"related-2"}]}}}]}`
	// Apple answers 409 to an empty list of iCloud containers when none was linked.
	containers := `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`
	containersUnlisted := strings.Replace(developerBundleResponseWithICloudOnly(), containers, `"cloudContainers":{"links":{"related":"/cloudContainers"}}`, 1)
	containersNone := strings.Replace(developerBundleResponseWithICloudOnly(), containers, `"cloudContainers":{"data":[]}`, 1)
	tests := []struct {
		name         string
		capability   string
		metadata     string
		settings     []BundleIDCapabilitySetting
		associations map[string][]string
		verifyBody   string
		currentBody  string
		reverseLinks bool
		patchStatus  int
		wantErr      string
		wantFlag     string
		wantPatch    bool
	}{
		{name: "CarPlay Audio", capability: "CARPLAY_PLAYABLE_CONTENT", wantPatch: true},
		{name: "association order no-op", capability: "CARPLAY_PLAYABLE_CONTENT", metadata: associationMetadata, currentBody: reorderedCurrent, associations: map[string][]string{"associatedBundleIds": {"related-2", "related-1"}}},
		{name: "association order readback", capability: "CARPLAY_PLAYABLE_CONTENT", metadata: associationMetadata, reverseLinks: true, associations: map[string][]string{"associatedBundleIds": {"related-1", "related-2"}}, wantPatch: true},
		{name: "future capability", capability: "Future_Simple_Capability", wantPatch: true},
		{name: "links-only unrelated relationship preserved", capability: "CARPLAY_PLAYABLE_CONTENT", currentBody: strings.ReplaceAll(developerBundleResponseWithICloudOnly(), `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`, `"cloudContainers":{"links":{"related":"/cloudContainers"}}`), wantPatch: true},
		{name: "unbounded zero-total nested placeholder preserved", capability: "CARPLAY_PLAYABLE_CONTENT", currentBody: strings.ReplaceAll(developerBundleResponseWithICloudOnly(), `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`, `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}],"meta":{"paging":{"total":0,"limit":2147483647}}}`), wantPatch: true},
		{name: "unrelated linkage duplicate", capability: "CARPLAY_PLAYABLE_CONTENT", currentBody: strings.ReplaceAll(developerBundleResponseWithICloudOnly(), `{"type":"cloudContainers","id":"cloud-1"}`, `{"type":"cloudContainers","id":"cloud-1"},{"type":"cloudContainers","id":"cloud-1"}`), wantErr: "invalid or duplicate relationship linkage"},
		{name: "unknown unrelated linkage preserved", capability: "CARPLAY_PLAYABLE_CONTENT", currentBody: strings.ReplaceAll(developerBundleResponseWithICloudOnly(), `{"type":"cloudContainers","id":"cloud-1"}`, `{"type":"cloudContainers","id":"cloud-1"},{"unknown":"kept"}`), wantPatch: true},
		{name: "links-only iCloud already on", capability: "ICLOUD", currentBody: strings.ReplaceAll(developerBundleResponseWithICloudOnly(), `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`, `"cloudContainers":{"links":{"related":"/cloudContainers"}}`)},
		{name: "iCloud container replaced", capability: "ICLOUD", currentBody: strings.Replace(developerBundleResponseWithICloudOnly(), `{"key":"ICLOUD_VERSION"}`, `{"key":"ICLOUD_VERSION","options":[{"key":"XCODE_6"}]}`, 1), associations: map[string][]string{"cloudContainers": {"cloud-2"}}, wantPatch: true},
		{name: "links-only iCloud containers replaced", capability: "ICLOUD", currentBody: strings.NewReplacer(`{"key":"ICLOUD_VERSION"}`, `{"key":"ICLOUD_VERSION","options":[{"key":"XCODE_6"}]}`, `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`, `"cloudContainers":{"links":{"related":"/cloudContainers"}}`).Replace(developerBundleResponseWithICloudOnly()), associations: map[string][]string{"cloudContainers": {"cloud-2"}}, wantPatch: true},
		{name: "iCloud container clear answered 409, none linked", capability: "ICLOUD", currentBody: containersUnlisted, verifyBody: containersNone, associations: map[string][]string{"cloudContainers": {}}, patchStatus: http.StatusConflict, wantPatch: true},
		{name: "iCloud container clear answered 409, still linked", capability: "ICLOUD", currentBody: containersUnlisted, verifyBody: developerBundleResponseWithICloudOnly(), associations: map[string][]string{"cloudContainers": {}}, patchStatus: http.StatusConflict, wantErr: "status 409", wantPatch: true},
		{name: "required settings supplied", capability: "DATA_PROTECTION", metadata: settingMetadata, settings: settings, wantPatch: true},
		{name: "required settings missing", capability: "DATA_PROTECTION", metadata: settingMetadata, wantErr: "DATA_PROTECTION_PERMISSION_LEVEL", wantFlag: "--settings-json"},
		{name: "configured enabled duplicate selected", capability: "DATA_PROTECTION", metadata: settingMetadata, currentBody: configuredDuplicate},
		{name: "option turned on", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithoutSettings, settings: broadcast(true), wantPatch: true},
		{name: "option turned off", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithBroadcast, settings: broadcast(false), wantPatch: true},
		{name: "option already on", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithBroadcast, settings: broadcast(true)},
		{name: "option already off", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithoutSettings, settings: broadcast(false)},
		{name: "empty option list turns options off", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithBroadcast, settings: []BundleIDCapabilitySetting{{Key: "PUSH_NOTIFICATION_FEATURES", Options: []BundleIDCapabilityOption{}}}, wantPatch: true},
		{name: "option not saved", capability: "PUSH_NOTIFICATIONS", metadata: broadcastMetadata, currentBody: unlinkedWithoutSettings, verifyBody: unlinkedWithoutSettings, settings: broadcast(true), wantErr: "could not be verified", wantPatch: true},
		{name: "required association missing", capability: "DATA_CONTAINER_ACCESS", metadata: `,"associations":[{"relationshipName":"associatedBundleIds","relationshipType":"bundleIds","minInstances":1,"maxLimit":1,"allowedInstances":"SINGLE"}]`, wantErr: "associatedBundleIds", wantFlag: "--associations-json"},
		{name: "required association supplied", capability: "DATA_CONTAINER_ACCESS", metadata: `,"associations":[{"relationshipName":"associatedBundleIds","relationshipType":"bundleIds","minInstances":1,"maxLimit":1,"allowedInstances":"SINGLE"}]`, associations: map[string][]string{"associatedBundleIds": {"related-1"}}, wantPatch: true},
		{name: "opt-in required", capability: "APPROVED_BUT_OPT_IN_REQUIRED", metadata: `,"optInRequired":true`, wantErr: "opt-in", wantFlag: "--capability"},
		{name: "save did not enable target", capability: "CARPLAY_PLAYABLE_CONTENT", verifyBody: developerBundleResponseWithPCCAndICloud(false), wantErr: "could not be verified", wantPatch: true},
		{name: "save dropped unrelated capability", capability: "CARPLAY_PLAYABLE_CONTENT", verifyBody: developerBundleResponse(true), wantErr: "could not be verified", wantPatch: true},
		{name: "ambiguous save applied", capability: "CARPLAY_PLAYABLE_CONTENT", patchStatus: http.StatusServiceUnavailable, wantPatch: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var patchBody []byte
			patches := 0
			reads := 0
			client := developerPortalTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch {
				case r.URL.Path == developerPortalTeamsPath:
					return developerPortalTestResponse(http.StatusOK, developerPortalTeamsFixture(), nil), nil
				case r.URL.Path == "/services-account/v1/capabilities":
					body := `{"data":[{"type":"capabilities","id":"` + tc.capability + `","attributes":{"name":"Capability","editable":true` + tc.metadata + `}}]}`
					return developerPortalTestResponse(http.StatusOK, body, http.Header{"csrf": []string{"token"}, "csrf_ts": []string{"time"}}), nil
				case r.URL.Path == "/services-account/v1/bundleIds/bundle-1" && r.Method == http.MethodPatch:
					patches++
					var err error
					patchBody, err = io.ReadAll(r.Body)
					if err != nil {
						t.Fatal(err)
					}
					status := tc.patchStatus
					if status == 0 {
						status = http.StatusOK
					}
					return developerPortalTestResponse(status, `{}`, nil), nil
				case r.URL.Path == "/services-account/v1/bundleIds/bundle-1" && r.Header.Get("X-HTTP-Method-Override") == http.MethodGet:
					reads++
					current := tc.currentBody
					if current == "" {
						current = developerBundleResponseWithICloudOnly()
					}
					body := current
					if reads > 1 {
						body = tc.verifyBody
						if body == "" {
							body = developerBundleResponseAfterPatch(t, current, patchBody)
						}
						if tc.reverseLinks {
							original := body
							body = strings.ReplaceAll(body, `[{"id":"related-1","type":"bundleIds"},{"id":"related-2","type":"bundleIds"}]`, `[{"id":"related-2","type":"bundleIds"},{"id":"related-1","type":"bundleIds"}]`)
							if body == original {
								t.Fatal("readback fixture did not reorder association linkage")
							}
						}
					}
					body = strings.ReplaceAll(body, "PRIVATE_CLOUD_COMPUTE", tc.capability)
					return developerPortalTestResponse(http.StatusOK, body, nil), nil
				default:
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
					return nil, nil
				}
			})
			result, err := client.EnableDeveloperBundleIDCapability(context.Background(), DeveloperBundleIDCapabilityEnableRequest{BundleID: "bundle-1", Capability: strings.ToLower(tc.capability), Settings: tc.settings, Associations: tc.associations})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				var inputErr *DeveloperCapabilityInputError
				if isInput := errors.As(err, &inputErr); isInput != (tc.wantFlag != "") || (isInput && inputErr.Flag != tc.wantFlag) {
					t.Fatalf("input error = %+v, want flag %q", inputErr, tc.wantFlag)
				}
				if tc.wantPatch {
					var unverified *DeveloperBundleIDCapabilityUnverifiedError
					if !errors.As(err, &unverified) {
						t.Fatalf("expected inspect-before-retry error, got %T", err)
					}
				}
			} else if err != nil || result == nil || !result.Enabled || result.Changed != tc.wantPatch || result.Capability != tc.capability {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			wantPatches := 0
			if tc.wantPatch {
				wantPatches = 1
			}
			if patches != wantPatches {
				t.Fatalf("PATCH count = %d, want %d", patches, wantPatches)
			}
			if !tc.wantPatch || tc.patchStatus == http.StatusConflict {
				return
			}
			capabilities := decodeDeveloperBundlePatchCapabilities(t, patchBody)
			if len(capabilities) != 1 {
				t.Fatalf("expected only the target capability, got %+v", capabilities)
			}
			target := capabilities[0]
			if id, err := developerBundleIDCapabilityID(target); err != nil || id != tc.capability {
				t.Fatalf("target capability = %q, error = %v", id, err)
			}
			if tc.settings != nil {
				var attributes struct {
					Settings json.RawMessage `json:"settings"`
				}
				want, err := json.Marshal(tc.settings)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(target.Attributes, &attributes); err != nil || string(attributes.Settings) != string(want) {
					t.Fatalf("settings = %s, error = %v, want %s", attributes.Settings, err, want)
				}
			}
			for name, want := range tc.associations {
				wantType := map[string]string{"associatedBundleIds": "bundleIds", "cloudContainers": "cloudContainers"}[name]
				resources, _, err := developerCapabilityAssociationResources(target.Relationships[name])
				got := make([]string, 0, len(resources))
				for _, resource := range resources {
					if resource.Type != wantType {
						t.Fatalf("%s links a %q", name, resource.Type)
					}
					got = append(got, resource.ID)
				}
				if err != nil || target.Relationships[name] == nil || !slices.Equal(got, want) {
					t.Fatalf("%s = %v, error = %v, want %v", name, got, err, want)
				}
			}
		})
	}
}

func TestDeveloperBundleIDCapabilityRejectsPartialNestedRelationships(t *testing.T) {
	partialSignals := map[string]string{
		"next link":   `"links":{"next":"/cloudContainers?page=2"}`,
		"short total": `"meta":{"paging":{"total":2,"limit":1}}`,
	}
	for _, enable := range []bool{true, false} {
		operation := "disable"
		if enable {
			operation = "enable"
		}
		for _, preflight := range []bool{true, false} {
			stage := "readback"
			if preflight {
				stage = "preflight"
			}
			for signal, partial := range partialSignals {
				t.Run(operation+"/"+stage+"/"+signal, func(t *testing.T) {
					patches := 0
					client := developerPortalTestClient(t, func(r *http.Request) (*http.Response, error) {
						switch {
						case r.URL.Path == developerPortalTeamsPath:
							return developerPortalTestResponse(http.StatusOK, developerPortalTeamsFixture(), nil), nil
						case r.URL.Path == "/services-account/v1/capabilities":
							return developerPortalTestResponse(http.StatusOK, developerCapabilityMetadata(true), http.Header{"csrf": {"token"}, "csrf_ts": {"time"}}), nil
						case r.URL.Path == "/services-account/v1/bundleIds/bundle-1" && r.Method == http.MethodPatch:
							patches++
							return developerPortalTestResponse(http.StatusOK, `{}`, nil), nil
						case r.URL.Path == "/services-account/v1/bundleIds/bundle-1" && r.Header.Get("X-HTTP-Method-Override") == http.MethodGet:
							enabled := !enable
							if patches > 0 {
								enabled = enable
							}
							body := developerBundleResponseWithPCCAndICloud(enabled)
							if preflight || patches > 0 {
								body = strings.Replace(body, `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}]}`, `"cloudContainers":{"data":[{"type":"cloudContainers","id":"cloud-1"}],`+partial+`}`, 1)
							}
							return developerPortalTestResponse(http.StatusOK, body, nil), nil
						default:
							t.Fatalf("unexpected offline request %s %s", r.Method, r.URL.String())
							return nil, nil
						}
					})
					var err error
					if enable {
						_, err = client.EnableDeveloperBundleIDCapability(context.Background(), DeveloperBundleIDCapabilityEnableRequest{BundleID: "bundle-1", Capability: "PRIVATE_CLOUD_COMPUTE"})
					} else {
						_, err = client.DisableDeveloperBundleIDCapability(context.Background(), DeveloperBundleIDCapabilityDisableRequest{BundleID: "bundle-1", Capability: "PRIVATE_CLOUD_COMPUTE"})
					}
					if err == nil || !strings.Contains(err.Error(), "cloudContainers") {
						t.Fatalf("partial nested relationship was accepted: %v", err)
					}
					expectedPatches := 0
					if !preflight {
						expectedPatches = 1
						var unverified *DeveloperBundleIDCapabilityUnverifiedError
						if !errors.As(err, &unverified) {
							t.Fatalf("readback did not return an unverified result: %T %v", err, err)
						}
					}
					if patches != expectedPatches {
						t.Fatalf("PATCH count = %d, want %d", patches, expectedPatches)
					}
				})
			}
		}
	}
}

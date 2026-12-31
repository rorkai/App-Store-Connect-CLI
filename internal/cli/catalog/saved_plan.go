package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	catalogPlanVersion   = 1
	catalogPlanByteLimit = 16 << 20
)

type savedCatalogPlan struct {
	SchemaVersion  int                     `json:"schemaVersion"`
	AppID          string                  `json:"appId"`
	ManifestSHA256 string                  `json:"manifestSha256"`
	RemoteSHA256   string                  `json:"remoteSha256"`
	Operations     []savedCatalogOperation `json:"operations"`
}

type savedCatalogOperation struct {
	Item            asc.CatalogItem `json:"item"`
	RequiresConfirm bool            `json:"requiresConfirm,omitempty"`
}

type catalogEvidenceKey struct{}

type catalogEvidence map[string]string

func readCatalogFile(path, label string, limit int64) ([]byte, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d MiB", label, limit>>20)
	}
	return data, nil
}

func catalogDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func readSavedCatalogPlan(path string) (savedCatalogPlan, []byte, error) {
	var plan savedCatalogPlan
	raw, err := readCatalogFile(path, "saved catalog plan", catalogPlanByteLimit)
	if err != nil {
		return plan, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&plan); err != nil || plan.SchemaVersion != catalogPlanVersion ||
		len(plan.ManifestSHA256) != sha256.Size*2 || len(plan.RemoteSHA256) != sha256.Size*2 || len(plan.Operations) == 0 {
		return plan, nil, fmt.Errorf("invalid or unsupported saved catalog plan")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return plan, nil, fmt.Errorf("invalid saved catalog plan")
	}
	canonical, err := canonicalCatalogJSON(plan)
	if err != nil || !bytes.Equal(canonical, compact.Bytes()) {
		return plan, nil, fmt.Errorf("saved catalog plan was edited or is invalid; generate it again")
	}
	return plan, canonical, nil
}

func buildSavedCatalogPlan(appID, manifestHash string, remote catalogEvidence, ops []operation) ([]byte, error) {
	remoteBytes, err := json.Marshal(remote)
	if err != nil {
		return nil, err
	}
	result := savedCatalogPlan{
		SchemaVersion:  catalogPlanVersion,
		AppID:          appID,
		ManifestSHA256: manifestHash,
		RemoteSHA256:   catalogDigest(remoteBytes),
		Operations:     make([]savedCatalogOperation, 0, len(ops)),
	}
	for _, op := range ops {
		if op.item.Deferred {
			return nil, shared.WithDiagnostic(unresolvedCatalogPlanError(ops), shared.DiagnosticStateNotReady, "")
		}
		result.Operations = append(result.Operations, savedCatalogOperation{Item: op.item, RequiresConfirm: op.destructive})
	}
	return canonicalCatalogJSON(result)
}

// unresolvedCatalogPlanError names what must exist before a plan can be saved,
// and the unsaved apply, which creates it and fills in the new IDs as it goes.
func unresolvedCatalogPlanError(ops []operation) error {
	const oneRun = "Without a saved plan, asc catalog apply --app APP_ID --file MANIFEST creates everything in one run; asc catalog plan without --out previews it"
	created := func(kind, key string) bool {
		return slices.ContainsFunc(ops, func(op operation) bool {
			return op.item.Kind == kind && op.item.Key == key && op.item.Action == "create"
		})
	}
	var parents, versions, commands []string
	for _, op := range ops {
		if op.item.Action != "create" {
			continue
		}
		command := ""
		switch op.item.Kind {
		case "group", "subscription", "inAppPurchase":
			if slices.ContainsFunc(ops, func(other operation) bool { return other.item.Deferred && deferredForParent(other.item, op.item) }) {
				parents = append(parents, fmt.Sprintf("%s %q", op.item.Kind, op.item.Key))
			}
			continue
		case "groupVersion":
			command = "asc subscriptions groups versions create --group-id GROUP_ID"
		case "subscriptionVersion":
			command = "asc subscriptions versions create --subscription-id SUBSCRIPTION_ID"
		case "inAppPurchaseVersion":
			command = "asc iap versions create --iap-id IAP_ID"
		default:
			continue
		}
		kind := strings.TrimSuffix(op.item.Kind, "Version")
		if !created(kind, op.item.Key) {
			versions = append(versions, fmt.Sprintf("%s %q", kind, op.item.Key))
			commands = append(commands, command)
		}
	}
	var steps []string
	if len(parents) > 0 {
		steps = append(steps, fmt.Sprintf("These do not exist yet: %s. First save and apply a plan for them without pricing, offers, or localizations", strings.Join(parents, ", ")))
	}
	if len(versions) > 0 {
		slices.Sort(commands)
		steps = append(steps, fmt.Sprintf("These need an editable version for their localizations: %s. Create each version with %s", strings.Join(versions, ", "), strings.Join(slices.Compact(commands), " or ")))
	}
	return fmt.Errorf("a saved plan needs the ID of everything it changes. %s. Then rerun catalog plan --out FILE with the original manifest. %s", strings.Join(steps, ". "), oneRun)
}

// deferredForParent reports whether item waits for the ID of the new parent.
func deferredForParent(item, parent asc.CatalogItem) bool {
	kind := strings.TrimSuffix(strings.TrimSuffix(item.Kind, "Localization"), "Pricing")
	if kind == "introductoryOffer" {
		kind = "subscription"
	}
	return kind == parent.Kind && (item.Key == parent.Key || strings.HasPrefix(item.Key, parent.Key+"/"))
}

func writeSavedCatalogPlan(path string, canonical []byte) error {
	var body bytes.Buffer
	if err := json.Indent(&body, canonical, "", "  "); err != nil {
		return err
	}
	body.WriteByte('\n')
	if body.Len() > catalogPlanByteLimit {
		return fmt.Errorf("saved catalog plan exceeds %d MiB", catalogPlanByteLimit>>20)
	}
	return rootfs.CreateNewFileAtomic(path, body.Bytes(), 0o600)
}

func recordCatalogEvidence(ctx context.Context, key string, value any) error {
	evidence, _ := ctx.Value(catalogEvidenceKey{}).(catalogEvidence)
	if evidence == nil {
		return nil
	}
	canonical, err := canonicalCatalogJSON(value)
	if err != nil {
		return err
	}
	digest := catalogDigest(canonical)
	if previous, ok := evidence[key]; ok && previous != digest {
		return fmt.Errorf("catalog changed while reading preflight state")
	}
	evidence[key] = digest
	return nil
}

func canonicalCatalogJSON(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var normalized any
	if err := decoder.Decode(&normalized); err != nil {
		return nil, err
	}
	return json.Marshal(normalized)
}

func savedCatalogFailure(err error, writeDispatched bool) (status, message string) {
	if !writeDispatched {
		return "failed", "The operation stopped before writing."
	}
	var response interface{ HTTPStatusCode() int }
	if errors.Is(err, readonly.ErrRefused) || (errors.As(err, &response) && response.HTTPStatusCode() >= 400 &&
		response.HTTPStatusCode() < 500 && response.HTTPStatusCode() != http.StatusRequestTimeout) {
		return "failed", "The write was refused."
	}
	return "unknown", "The write outcome is unknown. Read current state before attempting it again."
}

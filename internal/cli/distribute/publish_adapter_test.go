package distribute

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/distribution"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestLoadPublishStateRejectsInPlaceMutation(t *testing.T) {
	originalHook := publishAfterProtectedReadForTest
	t.Cleanup(func() { publishAfterProtectedReadForTest = originalHook })

	stateDir := t.TempDir()
	receiptPath := filepath.Join(stateDir, "receipt.json")
	linkPath := filepath.Join(stateDir, "link.json")
	writePrivatePublishTestState(
		t,
		receiptPath,
		linkPath,
		privatePublishTestReceipt(),
		distribution.SensitiveLinks{SchemaVersion: "1", InstallURL: "https://objects.example.com/install?secret"},
	)
	artifacts, err := openExistingArtifactPaths(receiptPath, linkPath)
	if err != nil {
		t.Fatal(err)
	}
	defer artifacts.close()
	publishAfterProtectedReadForTest = func(label string) {
		if label != "sensitive link artifact" {
			return
		}
		file, openErr := os.OpenFile(linkPath, os.O_APPEND|os.O_WRONLY, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		if _, writeErr := file.Write([]byte(" ")); writeErr != nil {
			_ = file.Close()
			t.Fatal(writeErr)
		}
		if closeErr := file.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
	}

	_, _, err = artifacts.loadState()
	if err == nil || !strings.Contains(err.Error(), "changed while reading") {
		t.Fatalf("mutated sensitive state error = %v", err)
	}
}

func TestOpenExistingArtifactPathsSupportsDistinctTopLevelParents(t *testing.T) {
	receiptDir, err := os.MkdirTemp(t.TempDir(), "asc-existing-receipt-*")
	if err != nil {
		t.Fatal(err)
	}
	linkDir, err := os.MkdirTemp(t.TempDir(), "asc-existing-link-*")
	if err != nil {
		t.Fatal(err)
	}

	receiptPath := filepath.Join(receiptDir, "receipt.json")
	linkPath := filepath.Join(linkDir, "link.json")
	writePrivatePublishTestState(
		t,
		receiptPath,
		linkPath,
		privatePublishTestReceipt(),
		distribution.SensitiveLinks{SchemaVersion: "1", InstallURL: "https://objects.example.com/install?secret"},
	)
	paths, err := openExistingArtifactPaths(receiptPath, linkPath)
	if err != nil {
		t.Fatal(err)
	}
	defer paths.close()
	if !paths.receiptExists || !paths.linkExists {
		t.Fatalf("artifact existence = receipt:%t link:%t, want both true", paths.receiptExists, paths.linkExists)
	}
}

func TestOpenExistingArtifactPathsChecksExistingFilesBeforeAliasProbe(t *testing.T) {
	originalAliasProbe := probeConfiguredArtifactAliasForPreflight
	t.Cleanup(func() { probeConfiguredArtifactAliasForPreflight = originalAliasProbe })
	probeConfiguredArtifactAliasForPreflight = func(artifactPaths) error {
		t.Fatal("existing-artifact verification attempted an artifact alias probe")
		return nil
	}

	stateDir := t.TempDir()
	_, err := openExistingArtifactPaths(
		filepath.Join(stateDir, "Publish.JSON"),
		filepath.Join(stateDir, "publish.json"),
	)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("openExistingArtifactPaths() error = %v, want missing-artifact error", err)
	}
}

func TestLoadPublishStateMissingDoesNotCreateArtifactParent(t *testing.T) {
	stateDir := t.TempDir()
	receiptPath := filepath.Join(stateDir, "missing", "receipt.json")
	linkPath := filepath.Join(stateDir, "missing", "link.json")
	artifacts, err := inspectArtifactPaths(receiptPath, linkPath)
	if err != nil {
		t.Fatal(err)
	}
	defer artifacts.close()
	if _, found, err := artifacts.loadState(); err != nil || found {
		t.Fatalf("loadState() = found:%t err:%v, want missing state without error", found, err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("loadState() created missing artifact parent: %v", err)
	}
}

func TestPublishCommandRecoveryRejectsHardLinkedArtifacts(t *testing.T) {
	for _, artifact := range []string{"receipt", "link"} {
		t.Run(artifact, func(t *testing.T) {
			originalLoad, originalStore, originalPublish, originalReverify := loadPreparedBundle, newObjectStore, runPublish, reverifyPublication
			t.Cleanup(func() {
				loadPreparedBundle, newObjectStore, runPublish, reverifyPublication = originalLoad, originalStore, originalPublish, originalReverify
			})
			bundleDir, bundle := privatePublishTestBundle(t)
			loadPreparedBundle = func(context.Context, rootfs.Root, time.Time) (*distribution.PreparedBundle, error) {
				return bundle(), nil
			}
			storeCalls := 0
			newObjectStore = func(context.Context, distribution.S3StoreConfig) (distribution.ObjectStore, time.Time, error) {
				storeCalls++
				return noOpStore{}, time.Time{}, nil
			}
			runPublish = func(context.Context, io.ReadSeeker, distribution.PreparedDescriptor, distribution.PublishOptions) (distribution.PublishReceipt, distribution.SensitiveLinks, error) {
				return privatePublishTestReceipt(), distribution.SensitiveLinks{
					SchemaVersion: "1",
					InstallURL:    "https://objects.example.com/bucket/app/page?X-Amz-Signature=hard-link-secret-canary",
				}, nil
			}
			reverifyPublication = func(context.Context, distribution.Verifier, distribution.PublishReceipt, distribution.SensitiveLinks, func() time.Time) error {
				return nil
			}
			stateDir := t.TempDir()
			receiptPath := filepath.Join(stateDir, "receipt.json")
			linkPath := filepath.Join(stateDir, "link.json")
			args := []string{
				"--bundle-dir", bundleDir, "--endpoint", "https://objects.example.com", "--region", "auto", "--bucket", "bucket", "--prefix", "app",
				"--verify-timeout", "1s", "--receipt", receiptPath, "--link-path", linkPath, "--output", "json",
			}
			if err := newPublishCommand(newDistributeTestDeps()).ParseAndRun(context.Background(), args); err != nil {
				t.Fatalf("initial publish: %v", err)
			}
			target := receiptPath
			if artifact == "link" {
				target = linkPath
			}
			if err := os.Link(target, filepath.Join(t.TempDir(), "exposed-copy")); err != nil {
				t.Skipf("hard links unavailable: %v", err)
			}
			err := newPublishCommand(newDistributeTestDeps()).ParseAndRun(context.Background(), args)
			if err == nil || !strings.Contains(err.Error(), "multiple hard links") {
				t.Fatalf("recovery error = %v, want hard-link rejection", err)
			}
			if storeCalls != 1 {
				t.Fatalf("object store calls = %d, want no recovery store call", storeCalls)
			}
		})
	}
}

func privatePublishTestBundle(t *testing.T) (string, func() *distribution.PreparedBundle) {
	t.Helper()
	dir := t.TempDir()
	ipaPath := filepath.Join(dir, "app.ipa")
	if err := os.WriteFile(ipaPath, []byte("ipa"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, func() *distribution.PreparedBundle {
		file, err := os.Open(ipaPath)
		if err != nil {
			t.Fatal(err)
		}
		return &distribution.PreparedBundle{
			IPA: file, IPASHA256: "sha", IPASize: 3,
			Descriptor: distribution.PreparedDescriptor{App: distribution.PreparedApp{BundleID: "com.example", Version: "1", BuildNumber: "2"}},
		}
	}
}

func privatePublishTestReceipt() distribution.PublishReceipt {
	return distribution.PublishReceipt{
		SchemaVersion: "1", Access: distribution.AccessPrivate, Bucket: "bucket", Prefix: "app",
		Artifact:   distribution.StoredObject{SHA256: "sha", SizeBytes: 3},
		App:        distribution.PreparedApp{BundleID: "com.example", Version: "1", BuildNumber: "2"},
		InstallURL: "https://downloads.example.com/install?X-Amz-Signature=REDACTED", Verified: true,
	}
}

func writePrivatePublishTestState(t *testing.T, receiptPath, linkPath string, receipt distribution.PublishReceipt, links distribution.SensitiveLinks) {
	t.Helper()
	receiptData, err := encodeJSON(receipt)
	if err != nil {
		t.Fatal(err)
	}
	stateData, err := encodeJSON(publishState{SchemaVersion: "1", Receipt: receipt, Links: links})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath, receiptData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linkPath, stateData, 0o600); err != nil {
		t.Fatal(err)
	}
}

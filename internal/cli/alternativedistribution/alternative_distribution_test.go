package alternativedistribution

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newTestDeps() *shared.Deps {
	return &shared.Deps{IO: &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}, LookupEnv: os.LookupEnv}
}

func TestAlternativeDistributionDomainsGetCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionDomainsGetCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --domain-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionDomainsCreateCommand_MissingDomain(t *testing.T) {
	cmd := newAlternativeDistributionDomainsCreateCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--reference-name", "Example"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --domain is missing, got %v", err)
	}
}

func TestAlternativeDistributionDomainsCreateCommand_MissingReferenceName(t *testing.T) {
	cmd := newAlternativeDistributionDomainsCreateCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--domain", "example.com"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --reference-name is missing, got %v", err)
	}
}

func TestAlternativeDistributionDomainsDeleteCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionDomainsDeleteCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --domain-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionDomainsDeleteCommand_MissingConfirm(t *testing.T) {
	cmd := newAlternativeDistributionDomainsDeleteCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--domain-id", "DOMAIN_ID"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --confirm is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysGetCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionKeysGetCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --key-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysCreateCommand_MissingApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	cmd := newAlternativeDistributionKeysCreateCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--public-key", "KEY"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysCreateCommand_MissingKey(t *testing.T) {
	cmd := newAlternativeDistributionKeysCreateCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--app", "APP_ID"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when key input is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysCreateCommandRefusesPrivateKeys(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(private)
	// The smallest structure of an encrypted key: an algorithm, then the data.
	encrypted, err := asn1.Marshal(struct {
		Algorithm pkix.AlgorithmIdentifier
		Data      []byte
	}{pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}}, []byte(strings.Repeat("k", 40) + "\n")})
	if err != nil {
		t.Fatal(err)
	}
	encryptedPath := filepath.Join(t.TempDir(), "key.der")
	if err := os.WriteFile(encryptedPath, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}
	pemText, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	errClient := errors.New("client requested")
	for _, test := range []struct {
		name, flag, value string
		wantClient        bool
	}{
		{name: "PEM file", flag: "--public-key-path", value: path},
		{name: "base64 without PEM lines", flag: "--public-key", value: encoded},
		{name: "base64 of a PEM file", flag: "--public-key", value: base64.StdEncoding.EncodeToString(pemText)},
		{name: "base64 without padding", flag: "--public-key", value: strings.TrimRight(encoded, "=")},
		{name: "encrypted binary file that ends in a line break", flag: "--public-key-path", value: encryptedPath},
		{name: "public key", flag: "--public-key", value: base64.StdEncoding.EncodeToString(public), wantClient: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newTestDeps()
			var stderr strings.Builder
			d.IO.ErrOut = &stderr
			d.Client = func() (*asc.Client, error) { return nil, errClient }
			cmd := newAlternativeDistributionKeysCreateCommand(d)
			if err := cmd.FlagSet.Parse([]string{"--app", "APP_ID", test.flag, test.value}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Exec(context.Background(), nil)
			if test.wantClient {
				if !errors.Is(err, errClient) {
					t.Fatalf("error = %v, want the public key accepted", err)
				}
				return
			}
			if err == nil || errors.Is(err, errClient) || !strings.Contains(stderr.String(), test.flag+" holds a private key") {
				t.Fatalf("error = %v, stderr = %q, want a refusal naming %s", err, stderr.String(), test.flag)
			}
			if strings.Contains(stderr.String()+err.Error(), encoded[:40]) {
				t.Fatal("the refusal prints the private key")
			}
		})
	}
}

func TestAlternativeDistributionKeysDeleteCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionKeysDeleteCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --key-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysDeleteCommand_MissingConfirm(t *testing.T) {
	cmd := newAlternativeDistributionKeysDeleteCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{"--key-id", "KEY_ID"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --confirm is missing, got %v", err)
	}
}

func TestAlternativeDistributionKeysAppCommand_MissingApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	cmd := newAlternativeDistributionKeysAppCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackagesGetCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackagesGetCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --package-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackagesCreateCommand_MissingAppStoreVersionID(t *testing.T) {
	cmd := newAlternativeDistributionPackagesCreateCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app-store-version-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackagesAppStoreVersionCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackagesAppStoreVersionCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app-store-version-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageVariantsCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageVariantsCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --variant-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageDeltasCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageDeltasCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --delta-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageVersionsGetCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageVersionsGetCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --version-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageVersionsListCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageVersionsListCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --package-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageVersionsDeltasCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageVersionsDeltasCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --version-id is missing, got %v", err)
	}
}

func TestAlternativeDistributionPackageVersionsVariantsCommand_MissingID(t *testing.T) {
	cmd := newAlternativeDistributionPackageVersionsVariantsCommand(newTestDeps())
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --version-id is missing, got %v", err)
	}
}

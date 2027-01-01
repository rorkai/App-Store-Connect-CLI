package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestOfferCodesValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "offer codes view missing offer code id",
			args:    []string{"subscriptions", "offers", "offer-codes", "view"},
			wantErr: "Error: --offer-code-id is required",
		},
		{
			name:    "offer codes create missing subscription id",
			args:    []string{"subscriptions", "offers", "offer-codes", "create"},
			wantErr: "Error: --subscription-id is required",
		},
		{
			name:    "offer codes create missing name",
			args:    []string{"subscriptions", "offers", "offer-codes", "create", "--subscription-id", "SUB_ID"},
			wantErr: "Error: --name is required",
		},
		{
			name:    "offer codes create missing customer eligibilities",
			args:    []string{"subscriptions", "offers", "offer-codes", "create", "--subscription-id", "SUB_ID", "--name", "SPRING"},
			wantErr: "Error: --offer-eligibility is required",
		},
		{
			name:    "offer codes update missing active",
			args:    []string{"subscriptions", "offers", "offer-codes", "update", "--offer-code-id", "OFFER_ID"},
			wantErr: "Error: --active is required",
		},
		{
			name:    "custom codes list missing offer code id",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "list"},
			wantErr: "Error: --offer-code-id is required",
		},
		{
			name:    "custom codes view missing custom code id",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "view"},
			wantErr: "Error: --custom-code-id is required",
		},
		{
			name:    "custom codes create missing offer code id",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "create", "--code", "SPRING", "--quantity", "10"},
			wantErr: "Error: --offer-code-id is required",
		},
		{
			name:    "custom codes create missing code",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "create", "--offer-code-id", "OFFER_ID", "--quantity", "10"},
			wantErr: "Error: --code is required",
		},
		{
			name:    "custom codes create missing quantity",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "create", "--offer-code-id", "OFFER_ID", "--code", "SPRING"},
			wantErr: "Error: --quantity is required",
		},
		{
			name:    "custom codes update missing active",
			args:    []string{"subscriptions", "offers", "offer-codes", "custom-codes", "update", "--custom-code-id", "CUSTOM_ID"},
			wantErr: "Error: --active is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(test.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				err := root.Run(context.Background())
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected ErrHelp, got %v", err)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestOfferCodesValuesWritesCSVFile(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values" {
			t.Fatalf("expected values path, got %s", req.URL.Path)
		}
		if req.Header.Get("Accept") != "text/csv" {
			t.Fatalf("expected Accept=text/csv, got %q", req.Header.Get("Accept"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("code\nABC123\nDEF456\n")),
			Header:     http.Header{"Content-Type": []string{"text/csv"}},
		}, nil
	})

	outputPath := filepath.Join(t.TempDir(), "codes.csv")
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--output", outputPath,
			"--format", "csv",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if got := string(data); got != "code\nABC123\nDEF456\n" {
		t.Fatalf("unexpected CSV output %q", got)
	}
}

func TestOfferCodesValuesWritesCSVFile_WriteFailure(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values" {
			t.Fatalf("expected values path, got %s", req.URL.Path)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("code\nABC123\n")),
			Header:     http.Header{"Content-Type": []string{"text/csv"}},
		}, nil
	})

	outputPath := filepath.Join(t.TempDir(), "codes.csv")
	if err := os.Mkdir(outputPath, 0o755); err != nil {
		t.Fatalf("mkdir output path: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--output", outputPath,
			"--format", "csv",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected write failure")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), "offer-codes values:") {
		t.Fatalf("expected offer-codes values error, got %v", runErr)
	}
	if info, err := os.Stat(outputPath); err != nil || !info.IsDir() {
		t.Fatalf("expected output path to remain directory, info=%v err=%v", info, err)
	}
}

func TestOfferCodesValuesRejectsInvalidFormat(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		name string
		args []string
	}{
		{
			name: "invalid format",
			args: []string{
				"subscriptions", "offers", "offer-codes", "values",
				"--batch-id", "batch-1",
				"--format", "yaml",
			},
		},
		{
			name: "root flags before subcommands",
			args: []string{
				"--profile", "ci",
				"subscriptions", "offers", "offer-codes", "values",
				"--batch-id", "batch-1",
				"--format", "yaml",
			},
		},
		{
			name: "mixed flag order",
			args: []string{
				"subscriptions", "offers", "offer-codes", "values",
				"--format", "yaml",
				"--batch-id", "batch-1",
			},
		},
		{
			name: "format value matches subcommand",
			args: []string{
				"subscriptions", "offers", "offer-codes", "values",
				"--batch-id", "batch-1",
				"--format", "values",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var code int
			stdout, stderr := captureOutput(t, func() {
				code = rootcmd.Run(test.args, "1.2.3")
			})

			if code != rootcmd.ExitUsage {
				t.Fatalf("expected exit code %d, got %d", rootcmd.ExitUsage, code)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "Error: --format must be text or csv") {
				t.Fatalf("expected format error, got %q", stderr)
			}
		})
	}
}

// TestOfferCodeBatchUpdatesSendActive guards the path that turns codes off:
// each command must PATCH its own resource and send false, not drop it.
func TestOfferCodeBatchUpdatesSendActive(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	commands := []struct {
		name         string
		args         []string
		resourceType string
		confirmOff   bool
	}{
		{
			name:         "subscription one-time codes",
			args:         []string{"subscriptions", "offers", "offer-codes", "one-time-codes", "update", "--batch-id", "code-1"},
			resourceType: "subscriptionOfferCodeOneTimeUseCodes",
			confirmOff:   true,
		},
		{
			name:         "iap custom codes",
			args:         []string{"iap", "offer-codes", "custom-codes", "update", "--custom-code-id", "code-1"},
			resourceType: "inAppPurchaseOfferCodeCustomCodes",
		},
		{
			name:         "iap one-time codes",
			args:         []string{"iap", "offer-codes", "one-time-codes", "update", "--one-time-code-id", "code-1"},
			resourceType: "inAppPurchaseOfferCodeOneTimeUseCodes",
			confirmOff:   true,
		},
	}

	for _, command := range commands {
		for _, active := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s active=%t", command.name, active), func(t *testing.T) {
				reg := asctest.NewRegistry(t)
				reg.Install()
				reg.Register(asctest.PATCH("/v1/"+command.resourceType+"/code-1").JSONBody(fmt.Sprintf(`{"data":{"type":%q,"id":"code-1","attributes":{"active":%t}}}`, command.resourceType, active)),
					asctest.JSON(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":"code-1","attributes":{"active":%t}}}`, command.resourceType, active)))

				args := append(append([]string{}, command.args...), "--active", fmt.Sprint(active), "--output", "json")
				if !active && command.confirmOff {
					args = append(args, "--confirm")
				}
				stdout, _, err := runCommand(t, args)
				if err != nil {
					t.Fatalf("run error: %v", err)
				}
				if requests := len(reg.Requests()); requests != 1 {
					t.Fatalf("expected 1 request, got %d", requests)
				}
				if !strings.Contains(stdout, `"id":"code-1"`) {
					t.Fatalf("expected updated resource in stdout, got %q", stdout)
				}
			})
		}
	}
}

// TestOneTimeCodeBatchTurnOffRequiresConfirm guards against permanently
// turning off a one-time use code batch without --confirm: Apple returns 409
// "Given oneTimeUse code is inactive" when --active true follows.
func TestOneTimeCodeBatchTurnOffRequiresConfirm(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	for _, args := range [][]string{
		{"subscriptions", "offers", "offer-codes", "one-time-codes", "update", "--batch-id", "code-1", "--active", "false"},
		{"iap", "offer-codes", "one-time-codes", "update", "--one-time-code-id", "code-1", "--active", "false"},
	} {
		t.Run(args[0], func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Install()

			assertUsageExitCode(t, args, "--confirm is required to turn off a one-time use code batch; turning it off is permanent")
			if requests := len(reg.Requests()); requests != 0 {
				t.Fatalf("expected no request, got %d", requests)
			}
		})
	}
}

func TestOfferCodesGenerateEnvironmentRequestAndOutput(t *testing.T) {
	t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
	baseArgs := []string{
		"subscriptions", "offers", "offer-codes", "generate",
		"--offer-code-id", "offer-1",
		"--quantity", "500",
		"--expiration-date", "2026-12-31",
	}
	withEnvironment := map[string]any{"numberOfCodes": float64(500), "expirationDate": "2026-12-31", "environment": "SANDBOX"}
	withoutEnvironment := map[string]any{"numberOfCodes": float64(500), "expirationDate": "2026-12-31"}

	tests := []struct {
		name       string
		extraArgs  []string
		wantAttrs  map[string]any
		wantStdout []string
	}{
		{
			name:       "lowercase value is sent normalized and the JSON output keeps Apple's environment",
			extraArgs:  []string{"--environment", "sandbox"},
			wantAttrs:  withEnvironment,
			wantStdout: []string{`"environment":"SANDBOX"`},
		},
		{
			name:       "table output shows the environment",
			extraArgs:  []string{"--environment", "SANDBOX", "--output-format", "table"},
			wantAttrs:  withEnvironment,
			wantStdout: []string{"Environment", "SANDBOX"},
		},
		{
			name:      "omitted flag does not send the attribute",
			wantAttrs: withoutEnvironment,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			attrs, err := json.Marshal(test.wantAttrs)
			if err != nil {
				t.Fatalf("marshal attributes: %v", err)
			}
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.POST("/v1/subscriptionOfferCodeOneTimeUseCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","attributes":`+string(attrs)+`,"relationships":{"offerCode":{"data":{"type":"subscriptionOfferCodes","id":"offer-1"}}}}}`),
				asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"batch-1","attributes":{"numberOfCodes":500,"expirationDate":"2026-12-31","active":true,"environment":"SANDBOX"}}}`))

			args := append(append([]string{}, baseArgs...), test.extraArgs...)
			stdout, stderr, runErr := runCommand(t, args)
			if runErr != nil {
				t.Fatalf("run error: %v (stderr=%q)", runErr, stderr)
			}
			for _, want := range test.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected stdout to contain %q, got %q", want, stdout)
				}
			}
		})
	}
}

func TestOfferCodesGenerateInvalidEnvironmentFailsBeforeHTTP(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	asctest.NewRegistry(t).Install()

	stdout, stderr, runErr := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "generate",
		"--offer-code-id", "offer-1",
		"--quantity", "5",
		"--expiration-date", "2026-12-31",
		"--environment", "beta",
	})

	if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Error: --environment must be one of: PRODUCTION, SANDBOX") {
		t.Fatalf("expected environment validation error, got %q", stderr)
	}
}

func offerCodeCSVResponse(body string) asctest.Responder {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"text/csv"}},
		}, nil
	}
}

func TestOfferCodesValuesRedeemURL(t *testing.T) {
	t.Run("text stdout with explicit --app", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"),
			offerCodeCSVResponse("code\nABC123\nDEF456\n"))

		stdout, stderr, err := runCommand(t, []string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--redeem-url",
			"--app", "6837858011",
		})
		if err != nil {
			t.Fatalf("run error: %v (stderr=%q)", err, stderr)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr, got %q", stderr)
		}
		want := "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123\n" +
			"https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=DEF456\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	})

	t.Run("csv file with explicit --app", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"),
			offerCodeCSVResponse("code\nABC123\nDEF456\n"))

		outputPath := filepath.Join(t.TempDir(), "redeem-codes.csv")
		stdout, stderr, err := runCommand(t, []string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--redeem-url",
			"--app", "6837858011",
			"--output", outputPath,
			"--format", "csv",
		})
		if err != nil {
			t.Fatalf("run error: %v (stderr=%q)", err, stderr)
		}
		if stdout != "" {
			t.Fatalf("expected empty stdout, got %q", stdout)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr, got %q", stderr)
		}
		data, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		want := "code,redeem_url\n" +
			"ABC123,https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123\n" +
			"DEF456,https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=DEF456\n"
		if got := string(data); got != want {
			t.Fatalf("csv = %q, want %q", got, want)
		}
	})

	t.Run("uses ASC_APP_ID fallback when --app is omitted", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		t.Setenv("ASC_APP_ID", "6837858011")

		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"),
			offerCodeCSVResponse("code\nABC123\n"))

		stdout, stderr, err := runCommand(t, []string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--redeem-url",
		})
		if err != nil {
			t.Fatalf("run error: %v (stderr=%q)", err, stderr)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr, got %q", stderr)
		}
		want := "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	})

	t.Run("resolves a bundle ID --app to the numeric app ID", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.offers", "limit=200"),
			asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"6837858011","attributes":{"bundleId":"com.example.offers"}}]}`))
		reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"),
			offerCodeCSVResponse("code\nABC123\n"))

		stdout, stderr, err := runCommand(t, []string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--redeem-url",
			"--app", "com.example.offers",
		})
		if err != nil {
			t.Fatalf("run error: %v (stderr=%q)", err, stderr)
		}
		want := "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	})

	// Catches links for an unrelated app whose name equals a stale configured bundle ID.
	t.Run("configured bundle ID is not looked up as an app name", func(t *testing.T) {
		for _, args := range [][]string{
			{"subscriptions", "offers", "offer-codes", "values", "--batch-id", "batch-1", "--redeem-url"},
			{"subscriptions", "offers", "offer-codes", "generate", "--offer-code-id", "offer-1", "--quantity", "500", "--expiration-date", "2099-12-31", "--redeem-url", "--output", filepath.Join(t.TempDir(), "codes.txt")},
			{"iap", "offer-codes", "one-time-codes", "values", "--one-time-code-id", "batch-1", "--redeem-url"},
		} {
			t.Setenv("ASC_APP_ID", "com.example.stale")
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.stale", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err == nil || !strings.Contains(err.Error()+stderr, `no app found for bundle ID "com.example.stale"`) || stdout != "" {
				t.Errorf("%v: err=%v stdout=%q stderr=%q", args, err, stdout, stderr)
			}
		}
	})

	t.Run("--app without --redeem-url fails before HTTP", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		reg.Install()

		assertUsageExitCode(t, []string{
			"subscriptions", "offers", "offer-codes", "values",
			"--batch-id", "batch-1",
			"--app", "6837858011",
		}, "--app requires --redeem-url")
		if len(reg.Requests()) != 0 {
			t.Fatalf("expected no HTTP requests, got %d", len(reg.Requests()))
		}
	})
}

func TestOfferCodesGenerateRedeemURLFile(t *testing.T) {
	t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.POST("/v1/subscriptionOfferCodeOneTimeUseCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","attributes":{"numberOfCodes":500,"expirationDate":"2026-12-31"},"relationships":{"offerCode":{"data":{"type":"subscriptionOfferCodes","id":"offer-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"batch-1","attributes":{"numberOfCodes":500,"expirationDate":"2026-12-31","active":true}}}`))
	reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"),
		offerCodeCSVResponse("code\n"+strings.Repeat("ABC123\n", 499)+"DEF456\n"))

	outputPath := filepath.Join(t.TempDir(), "generated-redeem-urls.txt")
	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "generate",
		"--offer-code-id", "offer-1",
		"--quantity", "500",
		"--expiration-date", "2026-12-31",
		"--output", outputPath,
		"--redeem-url",
		"--app", "6837858011",
	})
	if err != nil {
		t.Fatalf("run error: %v (stderr=%q)", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var out struct {
		Data struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				NumberOfCodes int `json:"numberOfCodes"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nstdout=%q", err, stdout)
	}
	if out.Data.ID != "batch-1" || out.Data.Type != "subscriptionOfferCodeOneTimeUseCodes" || out.Data.Attributes.NumberOfCodes != 500 {
		t.Fatalf("unexpected stdout response: %+v", out)
	}

	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read output file: %v", err)
	}
	want := strings.Repeat("https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123\n", 499) +
		"https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=DEF456\n"
	if got := string(data); got != want {
		t.Fatalf("output file = %q, want %q", got, want)
	}
}

// TestOfferCodesGenerateExistingOutputFailsBeforeHTTP guards against creating
// a batch, which cannot be undone, whose codes then cannot be written.
func TestOfferCodesGenerateExistingOutputFailsBeforeHTTP(t *testing.T) {
	t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()

	outputPath := filepath.Join(t.TempDir(), "codes.txt")
	if err := os.WriteFile(outputPath, []byte("earlier codes\n"), 0o600); err != nil {
		t.Fatalf("write existing output: %v", err)
	}
	_, _, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "generate",
		"--offer-code-id", "offer-1",
		"--quantity", "500",
		"--expiration-date", "2026-12-31",
		"--output", outputPath,
	})
	if err == nil || !strings.Contains(err.Error(), "output file already exists") {
		t.Fatalf("error = %v, want output file already exists", err)
	}
	if requests := len(reg.Requests()); requests != 0 {
		t.Fatalf("expected no request, got %d", requests)
	}
}

// TestOfferCodesGenerateUnwritableFolderFailsBeforeHTTP guards against creating
// a batch when the folder for its codes refuses new files.
func TestOfferCodesGenerateUnwritableFolderFailsBeforeHTTP(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("folder permissions are not enforced here")
	}
	t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()

	folder := t.TempDir()
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatalf("make folder read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })

	// The missing subfolder is created only when the codes are written.
	_, _, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "generate",
		"--offer-code-id", "offer-1",
		"--quantity", "500",
		"--expiration-date", "2026-12-31",
		"--output", filepath.Join(folder, "new", "codes.txt"),
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("error = %v, want a permission error", err)
	}
	if requests := len(reg.Requests()); requests != 0 {
		t.Fatalf("expected no request, got %d", requests)
	}
}

// TestOfferCodesGenerateFolderOutputFailsBeforeHTTP guards against creating a
// batch when --output names a folder, where no codes can be written.
func TestOfferCodesGenerateFolderOutputFailsBeforeHTTP(t *testing.T) {
	t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()

	folder := filepath.Join(t.TempDir(), "new-codes")
	for _, suffix := range []string{"/", "/."} {
		_, stderr, err := runCommand(t, []string{
			"subscriptions", "offers", "offer-codes", "generate",
			"--offer-code-id", "offer-1",
			"--quantity", "500",
			"--expiration-date", "2026-12-31",
			"--output", folder + suffix,
		})
		if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--output must be a file path, not a folder") {
			t.Fatalf("%s: error = %v, stderr = %q; want a usage error", suffix, err, stderr)
		}
	}
	if requests := len(reg.Requests()); requests != 0 {
		t.Fatalf("expected no request, got %d", requests)
	}
}

// TestOfferCodesGenerateFailedSaveNamesTheBatch guards against sending the user
// back to generate, which would create a second batch, and against saving only
// part of a batch as if it were complete.
func TestOfferCodesGenerateFailedSaveNamesTheBatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		values   asctest.Responder
		wantText string
		wantJSON string
	}{
		{name: "codes", wantText: "asc --strict-auth subscriptions offers offer-codes values --batch-id batch-1 --output NEW_FILE.", wantJSON: "asc subscriptions offers offer-codes values --batch-id BATCH_ID --output NEW_FILE."},
		{name: "redemption URLs", args: []string{"--redeem-url", "--app", "6837858011"}, wantText: "offer-codes values --batch-id batch-1 --output NEW_FILE --redeem-url --app 6837858011.", wantJSON: "offer-codes values --batch-id BATCH_ID --output NEW_FILE --redeem-url --app APP_ID."},
		{name: "fewer codes than the batch has", values: offerCodeCSVResponse("code\nABC123\nDEF456\n"), wantText: "offer-codes values --batch-id batch-1 --output NEW_FILE.", wantJSON: "offer-codes values --batch-id BATCH_ID --output NEW_FILE."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) }))
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.POST("/v1/subscriptionOfferCodeOneTimeUseCodes"),
				asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"batch-1","attributes":{"numberOfCodes":500,"expirationDate":"2026-12-31","active":true}}}`))
			values := tc.values
			if values == nil {
				values = asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
			}
			reg.Register(asctest.GET("/v1/subscriptionOfferCodeOneTimeUseCodes/batch-1/values"), values)

			outputPath := filepath.Join(t.TempDir(), "codes.txt")
			_, _, err := runCommand(t, append([]string{
				"--strict-auth", "subscriptions", "offers", "offer-codes", "generate",
				"--offer-code-id", "offer-1",
				"--quantity", "500",
				"--expiration-date", "2026-12-31",
				"--output", outputPath,
			}, tc.args...))
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, tc.wantText) {
				t.Fatalf("error = %#v, want a hint with %q", err, tc.wantText)
			}
			if got := shared.JSONRecoveryHint(err); !strings.Contains(got, tc.wantJSON) {
				t.Fatalf("JSON hint = %q, want %q", got, tc.wantJSON)
			}
			if _, err := os.Lstat(outputPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("output file exists after a failed save: %v", err)
			}
		})
	}
}

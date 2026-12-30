package cmdtest

import (
	"errors"
	"os"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestPerformanceDownloadRefusesExistingFileBeforeDownloading(t *testing.T) {
	for _, test := range []struct {
		name, existing string
		args           []string
	}{
		{"app with output", "metrics.json", []string{"--app", "123456789", "--output", "metrics.json", "--decompress"}},
		{"build default name", "perf_power_metrics_BUILD_ID.json", []string{"--build-id", "BUILD_ID"}},
		{"diagnostic default name", "diagnostic_logs_SIGNATURE_ID.json", []string{"--diagnostic-id", "SIGNATURE_ID"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(test.existing, []byte("saved"), 0o600); err != nil {
				t.Fatal(err)
			}
			clientCalls := 0
			client := func() (*asc.Client, error) {
				clientCalls++
				return nil, errors.New("client construction should not be attempted")
			}
			_, _, err := runRootWithDeps(t, client, append([]string{"performance", "download"}, test.args...)...)
			if rootcmd.ExitCodeFromError(err) != rootcmd.ExitError || err == nil || !strings.Contains(err.Error(), "output file already exists") || clientCalls != 0 {
				t.Fatalf("error = %v, client calls = %d; want the existing file refused before a client is made", err, clientCalls)
			}
		})
	}
}

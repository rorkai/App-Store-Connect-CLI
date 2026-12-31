package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestBuildBundleFileSizesFindsBundleOfBuild(t *testing.T) {
	const app = `{"type":"buildBundles","id":"bundle-app","attributes":{"bundleId":"com.example.app","bundleType":"APP"}}`
	const clip = `{"type":"buildBundles","id":"bundle-clip","attributes":{"bundleId":"com.example.app.Clip","bundleType":"APP_CLIP"}}`
	for _, test := range []struct {
		name, included string
		args           []string
		code           int
		stdout         string
		stderr         []string
	}{
		{"one bundle", app, nil, cmd.ExitSuccess, `"id":"size-1"`, nil},
		{"several bundles", app + "," + clip, nil, cmd.ExitUsage, "", []string{"bundle-app", "com.example.app.Clip", "APP_CLIP", "--id"}},
		{"no bundle", "", nil, cmd.ExitError, "", []string{`lists no build bundle for build "build-1"`}},
		{"both selectors", app, []string{"--id", "bundle-app"}, cmd.ExitUsage, "", []string{"--id and --build-id are mutually exclusive"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body := `{"data":{"type":"builds","id":"build-1"},"included":[` + test.included + `],"links":{}}`
				switch req.URL.Path {
				case "/v1/builds/build-1":
					if query := req.URL.Query(); req.Method != http.MethodGet || query.Get("include") != "buildBundles" || query.Get("limit[buildBundles]") != "50" {
						t.Errorf("bundle lookup = %s %s", req.Method, req.URL)
					}
				case "/v1/buildBundles/bundle-app/buildBundleFileSizes":
					body = `{"data":[{"type":"buildBundleFileSizes","id":"size-1","attributes":{"deviceModel":"iPhone17,1"}}],"links":{}}`
				default:
					t.Errorf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			args := append([]string{"build-bundles", "file-sizes", "list", "--build-id", "build-1"}, test.args...)
			d, stdout, stderr := newTestDeps(t, client)
			if code := cmd.RunWithDeps(args, "1.2.3", d); code != test.code {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, test.code, stderr)
			}
			if !strings.Contains(stdout.String(), test.stdout) || (test.stdout == "" && stdout.Len() != 0) {
				t.Fatalf("stdout = %q, want %q", stdout, test.stdout)
			}
			for _, want := range test.stderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

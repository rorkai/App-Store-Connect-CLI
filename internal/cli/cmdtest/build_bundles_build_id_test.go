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
		want           []string
	}{
		{"one bundle", app, nil, cmd.ExitSuccess, []string{`"id":"size-1"`}},
		{"several bundles", app + "," + clip, nil, cmd.ExitUsage, []string{"bundle-app", "com.example.app.Clip", "APP_CLIP", "--id"}},
		{"no bundle", "", nil, cmd.ExitError, []string{`lists no build bundle for build "build-1"`}},
		{"both selectors", app, []string{"--id", "bundle-app"}, cmd.ExitUsage, []string{"--id and --build-id are mutually exclusive"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body := `{"data":{"type":"builds","id":"build-1"},"included":[` + test.included + `],"links":{}}`
				switch req.URL.Path {
				case "/v1/builds/build-1":
				case "/v1/buildBundles/bundle-app/buildBundleFileSizes":
					body = `{"data":[{"type":"buildBundleFileSizes","id":"size-1","attributes":{"deviceModel":"iPhone17,1"}}],"links":{}}`
				default:
					t.Errorf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			args := append([]string{"build-bundles", "file-sizes", "list", "--build-id", "build-1"}, test.args...)
			stdout, stderr, err := runRootWithDeps(t, client, args...)
			if code := cmd.ExitCodeFromError(err); code != test.code {
				t.Fatalf("exit code = %d, want %d; error = %v", code, test.code, err)
			}
			got := stdout + stderr
			if err != nil {
				got += err.Error()
			}
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("output %q lacks %q", got, want)
				}
			}
		})
	}
}

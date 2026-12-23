package cmdtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

func TestShotsMatrix_Registered(t *testing.T) {
	root, _, rootStderr := shotsRootWithDeps(t)
	missing := filepath.Join(t.TempDir(), "matrix.json")
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", missing}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); !errors.Is(err, screenshots.ErrMatrixPlanRead) {
		t.Fatalf("expected missing matrix plan error, got %v", err)
	}
	stderr := rootStderr.String()
	if !strings.Contains(stderr, "Error:") {
		t.Fatalf("expected a usage diagnostic, got %q", stderr)
	}
}

func TestShotsMatrix_InvalidConcurrencyIsUsageError(t *testing.T) {
	root, _, rootStderr := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", filepath.Join(t.TempDir(), "matrix.json"), "--max-concurrency", "9"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	if !isUsageClassError(err) {
		t.Fatalf("expected usage error, got %v", err)
	}
	stderr := rootStderr.String()
	if !strings.Contains(stderr, "--max-concurrency must be between 1 and 8") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestShotsMatrix_LocalFakeRunProducesResultAndReview(t *testing.T) {
	binDir := t.TempDir()
	callLog := filepath.Join(t.TempDir(), "calls")
	templatePNG := filepath.Join(t.TempDir(), "template.png")
	writeShotsMatrixPNG(t, templatePNG)
	writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
test -s "$MATRIX_PROGRESS_PATH"
printf '%s\n' "$*" >> "$LOCATION_CALL_LOG"
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
if [ "$1" = "simctl" ] && [ "$2" = "ui" ] && [ "$4" = "appearance" ]; then
  printf '%s\n' light
  exit 0
fi
exit 0
`)
	writeShotsMatrixExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
set -eu
if [ "$1" = "list-simulators" ]; then exit 0; fi
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output" ]; then out="$2"; break; fi
  shift
done
cp "$AXE_TEMPLATE_PNG" "$out"
`)
	t.Setenv("AXE_TEMPLATE_PNG", templatePNG)
	t.Setenv("LOCATION_CALL_LOG", callLog)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	progressPath := filepath.Join(dir, "review", "progress.jsonl")
	if err := os.MkdirAll(filepath.Dir(progressPath), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MATRIX_PROGRESS_PATH", progressPath)
	basePath := filepath.Join(dir, "base.json")
	matrixPath := filepath.Join(dir, "matrix.json")
	rawDir := filepath.Join(dir, "raw")
	reviewDir := filepath.Join(dir, "review")
	writeShotsMatrixFile(t, basePath, `{"version":1,"app":{"bundle_id":"com.example.app"},"defaults":{"location":{"latitude":0,"longitude":0}},"steps":[{"action":"launch"},{"action":"screenshot","name":"home"}]}`)
	writeShotsMatrixFile(t, matrixPath, `{"version":1,"base_plan":"base.json","devices":[{"id":"phone","udid":"SIM-UDID"}],"locales":["en-US"],"appearances":["light"],"content_variants":[{"id":"default"}],"output":{"raw_dir":"`+rawDir+`","review_dir":"`+reviewDir+`"}}`)

	root, rootStdout, rootStderr := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", matrixPath, "--output", "json", "--progress-file", progressPath}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	stdout, stderr := rootStdout.String(), rootStderr.String()
	if stderr != "" {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
	var result struct {
		Status     string `json:"status"`
		TotalCells int    `json:"totalCells"`
		Cells      []struct {
			ID string `json:"id"`
			screenshotLocationOutput
		} `json:"cells"`
		Review struct {
			ManifestPath string `json:"manifestPath"`
			HTMLPath     string `json:"htmlPath"`
		} `json:"review"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal result: %v\nstdout=%s", err, stdout)
	}
	if result.Status != "success" || result.TotalCells != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(result.Cells) != 1 || result.Cells[0].Location == nil || result.Cells[0].Location.Status != "applied" {
		t.Fatalf("cell location receipts = %+v, want applied location", result.Cells)
	}
	calls, err := os.ReadFile(callLog)
	locationIndex := strings.Index(string(calls), "simctl location SIM-UDID set 0,0\n")
	launchIndex := strings.Index(string(calls), "simctl launch ")
	if err != nil || locationIndex < 0 || launchIndex < locationIndex || strings.Contains(string(calls), "location SIM-UDID clear") {
		t.Fatalf("xcrun calls = %q, error = %v; want location applied before launch and left in place", calls, err)
	}
	if strings.Contains(stdout, "total_cells") || strings.Contains(stdout, "manifest_path") {
		t.Fatalf("matrix output contains legacy snake_case fields: %s", stdout)
	}
	for _, path := range []string{result.Review.ManifestPath, result.Review.HTMLPath, filepath.Join(rawDir, "en-US", "phone", "light", "default", "home.png")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected artifact %q: %v", path, err)
		}
	}
	data, err := os.ReadFile(progressPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	wantEvents := []string{"run_started", "attempt_started", "attempt_finished", "cell_finished", "run_finished"}
	if len(lines) != len(wantEvents) {
		t.Fatalf("progress events = %s", data)
	}
	for i, line := range lines {
		var event struct {
			Event, CellID, Status string
			Attempt               int
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Event != wantEvents[i] {
			t.Fatalf("event %d = %+v", i, event)
		}
		if i > 0 && i < len(lines)-1 && event.CellID != result.Cells[0].ID {
			t.Fatalf("event ID = %q, cell = %q", event.CellID, result.Cells[0].ID)
		}
		if i == len(lines)-1 && event.Status != result.Status {
			t.Fatalf("final event = %+v, result = %+v", event, result)
		}
	}
	if strings.Contains(string(data), "SIM-UDID") || strings.Contains(string(data), "AppleLocale") {
		t.Fatalf("progress leaked execution details: %s", data)
	}
	manifest, err := os.ReadFile(result.Review.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if strings.Contains(string(manifest), "SIM-UDID") || strings.Contains(string(manifest), "AppleLocale") {
		t.Fatalf("manifest leaked execution details: %s", manifest)
	}
	var review struct {
		Cells []screenshotLocationOutput `json:"cells"`
	}
	if err := json.Unmarshal(manifest, &review); err != nil || len(review.Cells) != 1 || review.Cells[0].Location == nil || review.Cells[0].Location.Status != "applied" {
		t.Fatalf("review location receipt = %+v, error = %v; want applied location", review.Cells, err)
	}
}

func TestShotsMatrix_RetryRetainsAppliedLocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixtures require a Unix PATH")
	}
	for _, firstApplied := range []bool{true, false} {
		t.Run(map[bool]string{true: "earlier acknowledgement", false: "no acknowledgement"}[firstApplied], func(t *testing.T) {
			dir, binDir := t.TempDir(), t.TempDir()
			writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
if [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
if [ "$2" = "ui" ] && [ "$#" = "4" ]; then printf '%s\n' light; fi
if [ "$2" = "location" ]; then
  printf 'location\n' >> "$LOCATION_CALL_LOG"
  if [ "$LOCATION_ACK" != "yes" ] || [ -e "$LOCATION_APPLIED" ]; then exit 7; fi
  printf 'applied' > "$LOCATION_APPLIED"
fi
`)
			writeShotsMatrixExecutable(t, filepath.Join(binDir, "axe"), "#!/bin/sh\nexit 8\n")
			t.Setenv("PATH", binDir)
			t.Setenv("LOCATION_ACK", map[bool]string{true: "yes", false: "no"}[firstApplied])
			t.Setenv("LOCATION_APPLIED", filepath.Join(dir, "applied"))
			callLog := filepath.Join(dir, "location-calls")
			t.Setenv("LOCATION_CALL_LOG", callLog)
			basePath, matrixPath := filepath.Join(dir, "base.json"), filepath.Join(dir, "matrix.json")
			writeShotsMatrixFile(t, basePath, `{"version":1,"app":{"bundle_id":"com.example.fixture"},"defaults":{"location":{"latitude":1,"longitude":2}},"steps":[{"action":"screenshot","name":"home"}]}`)
			writeShotsMatrixFile(t, matrixPath, `{"version":1,"base_plan":"base.json","devices":[{"id":"phone","udid":"SIM-UDID"}],"locales":["en-US"],"appearances":["light"],"content_variants":[{"id":"default"}],"execution":{"max_attempts":2},"output":{"raw_dir":"raw","review_dir":"review"}}`)
			stdout, stderr, code := runWithDeps(t, nil, "screenshots", "matrix", "--plan", matrixPath, "--retry-backoff", "0s", "--output", "json")
			if code != 1 || !strings.Contains(stderr, "Error: screenshots matrix: one or more matrix cells failed") {
				t.Fatalf("exit=%d stderr=%q; want matrix failure", code, stderr)
			}
			calls, err := os.ReadFile(callLog)
			if err != nil || string(calls) != "location\nlocation\n" {
				t.Fatalf("location calls=%q error=%v; want both attempts", calls, err)
			}
			manifest, err := os.ReadFile(filepath.Join(dir, "review", "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string][]byte{"stdout": []byte(stdout), "review": manifest} {
				var result struct {
					Status            string
					Succeeded, Failed int
					Cells             []struct {
						Status   string
						Attempts int
						screenshotLocationOutput
					}
				}
				if err := json.Unmarshal(data, &result); err != nil {
					t.Fatalf("decode %s: %v", name, err)
				}
				if result.Status != "failed" || result.Succeeded != 0 || result.Failed != 1 || len(result.Cells) != 1 || result.Cells[0].Status != "failed" || result.Cells[0].Attempts != 2 {
					t.Fatalf("%s receipt=%+v; want failed cell after two attempts", name, result)
				}
				location := result.Cells[0].Location
				if firstApplied {
					if location == nil || location.Status != "applied" || location.Latitude == nil || *location.Latitude != 1 || location.Longitude == nil || *location.Longitude != 2 {
						t.Errorf("%s location=%+v; want retained acknowledgement for 1,2", name, location)
					}
				} else if location != nil {
					t.Errorf("%s location=%+v; no location attempt was acknowledged", name, location)
				}
			}
		})
	}
}

func TestShotsMatrix_OutputRootFailureStillPrintsReviewResult(t *testing.T) {
	binDir := t.TempDir()
	writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
printf '%s\n' '{"devices":{}}'
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.json")
	matrixPath := filepath.Join(dir, "matrix.json")
	rawPath := filepath.Join(dir, "raw-file")
	reviewDir := filepath.Join(dir, "review")
	writeShotsMatrixFile(t, basePath, `{"version":1,"app":{"bundle_id":"com.example.app"},"steps":[{"action":"screenshot","name":"home"}]}`)
	writeShotsMatrixFile(t, rawPath, "not a directory")
	writeShotsMatrixFile(t, matrixPath, `{"version":1,"base_plan":"base.json","devices":[{"id":"phone","udid":"SIM-UDID"}],"locales":["en-US"],"appearances":["light"],"content_variants":[{"id":"default"}],"output":{"raw_dir":"`+rawPath+`","review_dir":"`+reviewDir+`"}}`)

	root, rootStdout, _ := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", matrixPath, "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	runErr := root.Run(context.Background())
	stdout := rootStdout.String()
	if runErr == nil {
		t.Fatal("root.Run() error = nil, want output-root failure")
	}
	var result struct {
		Status string `json:"status"`
		Review *struct {
			ManifestPath string `json:"manifestPath"`
			HTMLPath     string `json:"htmlPath"`
		} `json:"review"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal structured result: %v\nstdout=%s", err, stdout)
	}
	if result.Status != "failed" || result.Review == nil {
		t.Fatalf("structured result = %+v, want failed result with review", result)
	}
	for _, path := range []string{result.Review.ManifestPath, result.Review.HTMLPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("review artifact %q missing after output-root failure: %v", path, err)
		}
	}
}

func writeShotsMatrixFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeShotsMatrixExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func writeShotsMatrixPNG(t *testing.T, path string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create PNG: %v", err)
	}
	defer file.Close()
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
}

// TestShotsMatrix_ResumeCapturesOnlyWhatChanged runs one plan repeatedly
// against fake tools and counts the captures of each run.
func TestShotsMatrix_ResumeCapturesOnlyWhatChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell tool fixtures")
	}
	bin, dir := t.TempDir(), t.TempDir()
	captures := filepath.Join(bin, "captures")
	writeShotsMatrixPNG(t, filepath.Join(bin, "template.png"))
	writeShotsMatrixExecutable(t, filepath.Join(bin, "xcrun"), `#!/bin/sh
case "$2" in
list) echo "{\"devices\":{\"$RUNTIME\":[{\"udid\":\"SIM\",\"state\":\"Booted\",\"isAvailable\":true,\"deviceTypeIdentifier\":\"iPhone-17\"},{\"udid\":\"SIM-2\",\"state\":\"Shutdown\",\"isAvailable\":true,\"deviceTypeIdentifier\":\"iPhone-17\"}]}}";;
ui) echo light;;
launch) echo "$*" > "$BIN/launched";;
esac
`)
	writeShotsMatrixExecutable(t, filepath.Join(bin, "axe"), `#!/bin/sh
if [ "$1" = "list-simulators" ]; then exit 0; fi
if [ -n "$FAIL" ] && grep -q "$FAIL" "$BIN/launched"; then exit 1; fi
if [ -n "$BLOCK_STATE" ]; then mkdir -p "$BLOCK_STATE"; fi
echo capture >> "$BIN/captures"
cp "$BIN/template.png" "$3"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BIN", bin)
	t.Setenv("RUNTIME", "iOS-26")
	t.Setenv("FAIL", "ja_JP")

	app := filepath.Join(dir, "Demo.app", "en.lproj")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	text := filepath.Join(app, "text.strings")
	writeShotsMatrixFile(t, text, "one")
	basePlan := `{"version":1,"app":{"bundle_id":"com.example.app"},"steps":[{"action":"launch"},{"action":"screenshot","name":"home"}]}`
	writeShotsMatrixFile(t, filepath.Join(dir, "base.json"), basePlan)
	plan := filepath.Join(dir, "matrix.json")
	matrix := `{"version":1,"base_plan":"base.json","inputs":["Demo.app"],"devices":[{"id":"phone","udid":"SIM"}],"locales":["en-US","ja-JP"],"appearances":["light"],"content_variants":[{"id":"default"},{"id":"empty","launch_arguments":["--empty"]%s}],"output":{"raw_dir":"raw","review_dir":"review"}}`
	writeShotsMatrixFile(t, plan, fmt.Sprintf(matrix, ""))

	for _, step := range []struct {
		name                     string
		change                   func()
		args                     []string
		total, captured, skipped int
		wantErr                  bool
	}{
		{name: "first run with a failing locale", total: 4, captured: 2, wantErr: true},
		{name: "failed cells only", change: func() { t.Setenv("FAIL", "") }, total: 4, captured: 2, skipped: 2},
		{name: "nothing changed", total: 4, skipped: 4},
		{name: "one image edited", change: func() {
			writeShotsMatrixFile(t, filepath.Join(dir, "raw", "ja-JP", "phone", "light", "empty", "home.png"), "edited")
		}, total: 4, captured: 1, skipped: 3},
		{name: "input changed, filtered", change: func() { writeShotsMatrixFile(t, text, "two") }, args: []string{"--locale", "ja_JP", "--device", "phone", "--content-variant", "default,empty"}, total: 2, captured: 2},
		{name: "filtered run kept its cells", total: 4, captured: 2, skipped: 2},
		{name: "simulator runtime changed", change: func() { t.Setenv("RUNTIME", "iOS-27") }, total: 4, captured: 4},
		{name: "steps changed", change: func() {
			writeShotsMatrixFile(t, filepath.Join(dir, "base.json"), `{"version":1,"app":{"bundle_id":"com.example.app"},"steps":[{"action":"launch"},{"action":"wait","duration_ms":1},{"action":"screenshot","name":"home"}]}`)
		}, total: 4, captured: 4},
		{name: "one variant got its own steps", change: func() {
			writeShotsMatrixFile(t, plan, fmt.Sprintf(matrix, `,"steps":[{"action":"screenshot","name":"home"}]`))
		}, total: 4, captured: 2, skipped: 2},
		{name: "added pool simulator not ready", change: func() {
			writeShotsMatrixFile(t, plan, strings.Replace(fmt.Sprintf(matrix, ""), `"udid":"SIM"`, `"udids":["SIM","SIM-2"]`, 1))
		}, total: 4, wantErr: true},
		{name: "variant renamed", change: func() {
			writeShotsMatrixFile(t, plan, strings.Replace(fmt.Sprintf(matrix, ""), `"id":"empty"`, `"id":"blank"`, 1))
		}, total: 4, captured: 2, skipped: 2},
		{name: "variant removed", change: func() {
			writeShotsMatrixFile(t, plan, strings.Replace(fmt.Sprintf(matrix, ""), `,{"id":"empty","launch_arguments":["--empty"]}`, "", 1))
		}, total: 2, skipped: 2},
		{name: "removed variant restored", change: func() {
			writeShotsMatrixFile(t, plan, strings.Replace(fmt.Sprintf(matrix, ""), `"id":"empty"`, `"id":"blank"`, 1))
		}, total: 4, captured: 2, skipped: 2},
	} {
		if step.change != nil {
			step.change()
		}
		if err := os.RemoveAll(captures); err != nil {
			t.Fatal(err)
		}
		root, stdout, _ := shotsRootWithDeps(t)
		if err := root.Parse(append([]string{"screenshots", "matrix", "--plan", plan, "--resume", "--output", "json"}, step.args...)); err != nil {
			t.Fatal(err)
		}
		if err := root.Run(context.Background()); (err != nil) != step.wantErr {
			t.Fatalf("%s: error = %v\n%s", step.name, err, stdout)
		}
		var result struct{ TotalCells, Skipped int }
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(captures)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if captured := bytes.Count(data, []byte("capture\n")); result.TotalCells != step.total || captured != step.captured || result.Skipped != step.skipped {
			t.Errorf("%s: total=%d captured=%d skipped=%d, want %d/%d/%d", step.name, result.TotalCells, captured, result.Skipped, step.total, step.captured, step.skipped)
		}
	}

	state := filepath.Join(dir, "review", ".asc-matrix-resume.json")
	if data, err := os.ReadFile(state); err != nil || !strings.Contains(string(data), "|blank") || strings.Contains(string(data), "|empty") {
		t.Fatalf("resume state after a variant was renamed: error = %v\n%s", err, data)
	}
	manifest := filepath.Join(dir, "review", "manifest.json")
	review, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeShotsMatrixFile(t, state, "{")
	root, stdout, _ := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", plan, "--resume", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	if err := root.Run(context.Background()); err == nil || !strings.Contains(err.Error(), state) || !strings.Contains(err.Error(), "delete the file") {
		t.Fatalf("damaged resume state: error = %v, want its path and how to recover", err)
	}
	if after, err := os.ReadFile(manifest); err != nil || !bytes.Equal(after, review) || stdout.String() != "" {
		t.Fatalf("damaged resume state: review error = %v, stdout = %q; want the previous review kept and no result", err, stdout)
	}

	// The first capture puts a directory where the state would be saved.
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOCK_STATE", state)
	root, stdout, stderr := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "matrix", "--plan", plan, "--resume", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	err = root.Run(context.Background())
	var result struct {
		Status    string
		Succeeded int
	}
	if jsonErr := json.Unmarshal(stdout.Bytes(), &result); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	if err != nil || result.Status != "success" || result.Succeeded != 4 || !strings.Contains(stderr.String(), "Warning: resume state was not saved") {
		t.Fatalf("unsaved resume state: result = %+v, error = %v, stderr = %q; want every capture to count and a warning", result, err, stderr)
	}
}

func TestShotsMatrix_SelectionUsageErrors(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		alias = dir // The platform has no symlinks.
	}
	plan := filepath.Join(dir, "matrix.json")
	if err := os.Mkdir(filepath.Join(dir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeShotsMatrixFile(t, filepath.Join(dir, "base.json"), `{"version":1,"app":{"bundle_id":"com.example.app"},"steps":[{"action":"screenshot","name":"home"}]}`)
	for _, test := range []struct{ inputs, flag, value, want string }{
		{`[]`, "--resume", "", "--resume requires inputs"},
		{`["Missing.app"]`, "--resume", "", `inputs[0] "Missing.app"`},
		{`["."]`, "--resume", "", "must not be or contain"},
		{`["screenshots/matrix/review/manifest.json"]`, "--resume", "", "must not be or contain"},
		{`["screenshots/matrix/raw/en-US"]`, "--device", "phone", "must not be or contain"},
		{`["screenshots/matrix/raw/ja-JP"]`, "--locale", "en-US", "must not be or contain"},
		{`["build"]`, "--resume", "--progress-file=" + filepath.Join(dir, "build", "progress.jsonl"), `progress.jsonl", which the run writes`},
		{`[]`, "--locale", "fr-FR", `--locale "fr-FR" is not in the matrix plan`},
		{`[]`, "--device", "tablet", `--device "tablet" is not in the matrix plan`},
		{`[]`, "--content-variant", ",", "--content-variant must not be empty"},
		{`["` + filepath.ToSlash(filepath.Join(alias, "screenshots", "matrix")) + `"]`, "--resume", "", "must not be or contain"},
	} {
		writeShotsMatrixFile(t, plan, `{"version":1,"base_plan":"base.json","inputs":`+test.inputs+`,"devices":[{"id":"phone","udid":"SIM"}],"locales":["en-US","ja-JP"],"appearances":["light"],"content_variants":[{"id":"default"}]}`)
		args := []string{"screenshots", "matrix", "--plan", plan, test.flag}
		if test.value != "" {
			args = append(args, test.value)
		}
		root, stdout, stderr := shotsRootWithDeps(t)
		if err := root.Parse(args); err != nil {
			t.Fatal(err)
		}
		if err := root.Run(context.Background()); !errors.Is(err, flag.ErrHelp) || stdout.String() != "" || !strings.Contains(stderr.String(), test.want) {
			t.Errorf("%s %s: error = %v, stderr = %q, want %q", test.flag, test.value, err, stderr, test.want)
		}
	}
}

package cmdtest

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	xcodecmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/xcode"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// Local tools (xcrun, the frame renderer) are not App Store Connect requests,
// so the command's request budget is not what ends them. Each run gives them
// a deadline of their own even when the command sets none.
func TestLocalToolStepsHaveTheirOwnDeadlineWithoutACommandDeadline(t *testing.T) {
	tests := []struct {
		name string
		// install replaces the tool with one that calls observe with the
		// context the command gave it, and returns the command's arguments.
		install func(t *testing.T, observe func(context.Context)) []string
	}{
		{
			name: "xcode test junit",
			install: func(t *testing.T, observe func(context.Context)) []string {
				t.Cleanup(xcodecmd.SetXCResultSummaryLoaderForTesting(func(ctx context.Context, _ string) (*localxcode.TestSummary, error) {
					observe(ctx)
					return &localxcode.TestSummary{Total: 1, Passed: 1}, nil
				}))
				return []string{"xcode", "test", "junit", "--xcresult", "Test.xcresult", "--report-file", filepath.Join(t.TempDir(), "junit.xml"), "--output", "json"}
			},
		},
		{
			name: "xcode test-destinations",
			install: func(t *testing.T, observe func(context.Context)) []string {
				t.Cleanup(xcodecmd.SetSimulatorListLoaderForTesting(func(ctx context.Context) ([]byte, error) {
					observe(ctx)
					return []byte(`{"runtimes":[],"devices":{}}`), nil
				}))
				return []string{"xcode", "test-destinations", "--platform", "iOS", "--output", "json"}
			},
		},
		{
			name: "screenshots frame",
			install: func(t *testing.T, observe func(context.Context)) []string {
				rawPath := filepath.Join(t.TempDir(), "raw.png")
				writeFramePNG(t, rawPath, makeRawImage(100, 220))
				installMockFrame(t, func(ctx context.Context, req screenshots.FrameRequest) (*screenshots.FrameResult, error) {
					observe(ctx)
					return frameResultWithWrittenPNG(t, req.OutputPath, screenshots.FrameResult{Device: "iphone-air"}), nil
				})
				return []string{"screenshots", "frame", "--input", rawPath, "--output-dir", filepath.Join(t.TempDir(), "framed"), "--output", "json"}
			},
		},
		{
			name: "screenshots frame --input-dir",
			install: func(t *testing.T, observe func(context.Context)) []string {
				inputDir := t.TempDir()
				writeFramePNG(t, filepath.Join(inputDir, "raw.png"), makeRawImage(100, 220))
				installMockFrame(t, func(ctx context.Context, req screenshots.FrameRequest) (*screenshots.FrameResult, error) {
					observe(ctx)
					return frameResultWithWrittenPNG(t, req.OutputPath, screenshots.FrameResult{Device: "iphone-air"}), nil
				})
				return []string{"screenshots", "frame", "--input-dir", inputDir, "--output-dir", filepath.Join(t.TempDir(), "framed"), "--output", "json"}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

			var mu sync.Mutex
			var remaining []time.Duration
			var unbounded int
			args := tt.install(t, func(ctx context.Context) {
				mu.Lock()
				defer mu.Unlock()
				deadline, ok := ctx.Deadline()
				if !ok {
					unbounded++
					return
				}
				remaining = append(remaining, time.Until(deadline))
			})

			d, _, stderr := newTestDeps(t, nil)
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
			code := runWithDepsOnFakeClock(t, d, "1.2.3", args...)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			mu.Lock()
			defer mu.Unlock()
			if unbounded > 0 || len(remaining) == 0 {
				t.Fatalf("tool ran %d time(s) without a deadline and %d with one, want every run bounded", unbounded, len(remaining))
			}
			for _, left := range remaining {
				if left != asc.DefaultTimeout {
					t.Fatalf("tool deadline %v away, want the %v request timeout", left, asc.DefaultTimeout)
				}
			}
		})
	}
}

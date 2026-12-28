package cmdtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches the JSON error hiding which input an Asset Library upload refused:
// it never prints the text message, so the type and hint must say it.
func TestAssetLibraryUploadInputErrorsNameTheProblemInJSON(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir) // no ffprobe
	video, text := filepath.Join(dir, "video.mp4"), filepath.Join(dir, "text.png")
	for _, path := range []string{video, text} {
		if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stopped, refusing := t.TempDir(), t.TempDir()
	for stub, last := range map[string]string{stopped: "kill -9 $$", refusing: "exit 1"} {
		if err := os.WriteFile(filepath.Join(stub, "ffprobe"), []byte("#!/bin/sh\n"+last+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stubs := map[string]string{"stopped ffprobe": stopped, "video ffprobe refuses": refusing}
	for _, tc := range []struct {
		name     string
		args     []string
		wantType string
		wantHint string
	}{
		{"missing ffprobe", []string{"videos", "upload", "--library-id", "lib", "--file", video}, "dependency_failed", "FFmpeg is installed"},
		{"stopped ffprobe", []string{"videos", "upload", "--library-id", "lib", "--file", video}, "dependency_failed", "ffprobe -version runs"},
		{"video ffprobe refuses", []string{"videos", "upload", "--library-id", "lib", "--file", video}, "file_invalid_format", "asc asset-library specs"},
		{"missing file", []string{"videos", "upload", "--library-id", "lib", "--file", filepath.Join(dir, "none.mp4")}, "file_not_found", "names an existing file"},
		{"wrong extension", []string{"videos", "upload", "--library-id", "lib", "--file", text}, "file_invalid_format", "asc asset-library specs"},
		{"not an image", []string{"images", "upload", "--library-id", "lib", "--file", text}, "file_invalid_format", "asc asset-library specs"},
		{"unknown category", []string{"images", "upload", "--library-id", "lib", "--file", text, "--category", "OTHER"}, "invalid_input", "--category must be one of"},
		{"both selectors", []string{"videos", "upload", "--library-id", "lib", "--app", "123456789", "--file", video}, "conflicting_input", "either --app or --library-id"},
		{"no selector", []string{"images", "upload", "--file", text}, "required_input_missing", "--library-id LIBRARY_ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if stub := stubs[tc.name]; stub != "" {
				if runtime.GOOS == "windows" {
					t.Skip("POSIX ffprobe fixture")
				}
				t.Setenv("PATH", stub)
			}
			args := append([]string{"--error-format", "json", "asset-library"}, tc.args...)
			_, stderr, exitCode := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), args...)
			assertSingleJSONErrorEnvelope(t, exitCode, stderr)
			var envelope struct{ Error struct{ Type, Hint string } }
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode %q: %v", stderr, err)
			}
			if exitCode != rootcmd.ExitUsage || envelope.Error.Type != tc.wantType || !strings.Contains(envelope.Error.Hint, tc.wantHint) {
				t.Fatalf("exit %d, error %+v; want type %s and hint %q", exitCode, envelope.Error, tc.wantType, tc.wantHint)
			}
		})
	}
}

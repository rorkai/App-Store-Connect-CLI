package xcode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestXcodeInjectReportsManifestRelativePathsForRelativeManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(".asc", 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(".asc", "icon.txt"), []byte("icon\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	writeXcodeInjectTestManifest(t, filepath.Join(".asc", "deployment.json"), `{
		"outputs": [
			{"type": "text", "path": "../Generated/version.txt", "contents": "1.2.3\n"},
			{"type": "copy", "source": "icon.txt", "path": "../Generated/icon.txt"}
		]
	}`)

	result, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: filepath.Join(".asc", "deployment.json"), Overwrite: true})
	if err != nil {
		t.Fatalf("runXcodeInject() error = %v", err)
	}
	if len(result.Outputs) != 2 {
		t.Fatalf("outputs = %#v, want 2 entries", result.Outputs)
	}
	// A relative --manifest must keep manifest-relative result paths, matching
	// the pre-rooting output contract.
	if want := filepath.Join("Generated", "version.txt"); result.Outputs[0].Path != want {
		t.Fatalf("outputs[0].path = %q, want %q", result.Outputs[0].Path, want)
	}
	if want := filepath.Join("Generated", "icon.txt"); result.Outputs[1].Path != want {
		t.Fatalf("outputs[1].path = %q, want %q", result.Outputs[1].Path, want)
	}
	if want := filepath.Join(".asc", "icon.txt"); result.Outputs[1].Source != want {
		t.Fatalf("outputs[1].source = %q, want %q", result.Outputs[1].Source, want)
	}
}

func TestXcodeInjectRejectsParentTraversingOutputPath(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "text", "path": "../escaped.txt", "contents": "attacker\n"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want traversal rejection")
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(dir), "escaped.txt")); statErr == nil {
		t.Fatal("output escaped the manifest root")
	}
}

func TestXcodeInjectRejectsAbsoluteOutputPath(t *testing.T) {
	dir := t.TempDir()
	externalPath := filepath.Join(t.TempDir(), "escaped.txt")
	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "text", "path": "`+filepath.ToSlash(externalPath)+`", "contents": "attacker\n"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want absolute path rejection")
	}
	if _, statErr := os.Stat(externalPath); statErr == nil {
		t.Fatal("output escaped the manifest root")
	}
}

func TestXcodeInjectRejectsParentTraversingCopySource(t *testing.T) {
	dir := t.TempDir()
	secretDir := t.TempDir()
	secretPath := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("local secret"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	// A sibling directory of the manifest root reached with "..".
	nested := filepath.Join(dir, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "outside.txt"), []byte("root level"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	manifestPath := filepath.Join(nested, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "copy", "source": "../outside.txt", "path": "Generated/Copied.txt"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want copy source traversal rejection")
	}
	if _, statErr := os.Stat(filepath.Join(nested, "Generated", "Copied.txt")); statErr == nil {
		t.Fatal("copy produced an artifact from a source outside the manifest root")
	}
}

func TestXcodeInjectRejectsAbsoluteCopySource(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("local secret"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "copy", "source": "`+filepath.ToSlash(secretPath)+`", "path": "Generated/Copied.txt"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want copy source rejection")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "Generated", "Copied.txt")); statErr == nil {
		t.Fatal("copy produced an artifact from an absolute source")
	}
}

func TestXcodeInjectRejectsEscapingSymlinkedOutputParent(t *testing.T) {
	dir := t.TempDir()
	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(dir, "Generated")); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "text", "path": "Generated/Info.plist", "contents": "attacker\n"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want symlink rejection")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("runXcodeInject() error = %v, want symlink rejection", err)
	}
	if _, statErr := os.Stat(filepath.Join(external, "Info.plist")); statErr == nil {
		t.Fatal("output escaped through a symlinked parent")
	}
}

func TestXcodeInjectRejectsEscapingSymlinkedCopySource(t *testing.T) {
	dir := t.TempDir()
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "secret.txt"), []byte("local secret"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Symlink(external, filepath.Join(dir, "Assets")); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "copy", "source": "Assets/secret.txt", "path": "Generated/Copied.txt"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want symlink rejection")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("runXcodeInject() error = %v, want symlink rejection", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "Generated", "Copied.txt")); statErr == nil {
		t.Fatal("copy produced an artifact from a symlinked external source")
	}
}

func TestXcodeInjectRejectsSymlinkedCopySourceFile(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("local secret"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Symlink(secretPath, filepath.Join(dir, "Contents.json")); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "copy", "source": "Contents.json", "path": "Generated/Copied.json"}
		]
	}`)

	_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
	if err == nil {
		t.Fatal("runXcodeInject() error = nil, want symlink rejection")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("runXcodeInject() error = %v, want symlink rejection", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "Generated", "Copied.json")); statErr == nil {
		t.Fatal("copy produced an artifact from a symlinked source file")
	}
}

func TestXcodeInjectPreservesWhitespaceInCopySourcePath(t *testing.T) {
	dir := t.TempDir()
	sourceName := " source.txt "
	if err := os.WriteFile(filepath.Join(dir, sourceName), []byte("exact source\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "copy", "source": " source.txt ", "path": "copied.txt"}
		]
	}`)

	result, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath})
	if err != nil {
		t.Fatalf("runXcodeInject() error = %v", err)
	}
	if want := filepath.Join(dir, sourceName); result.Outputs[0].Source != want {
		t.Fatalf("reported source = %q, want exact path %q", result.Outputs[0].Source, want)
	}
	got, err := os.ReadFile(filepath.Join(dir, "copied.txt"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if want := "exact source\n"; string(got) != want {
		t.Fatalf("copied contents = %q, want %q", got, want)
	}
}

func TestXcodeInjectPreservesWhitespaceInOutputPath(t *testing.T) {
	dir := t.TempDir()
	outputName := " generated.txt "
	manifestPath := filepath.Join(dir, "deployment.json")
	writeXcodeInjectTestManifest(t, manifestPath, `{
		"outputs": [
			{"type": "text", "path": " generated.txt ", "contents": "exact output\n"}
		]
	}`)

	result, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath})
	if err != nil {
		t.Fatalf("runXcodeInject() error = %v", err)
	}
	if want := filepath.Join(dir, outputName); result.Outputs[0].Path != want {
		t.Fatalf("reported output = %q, want exact path %q", result.Outputs[0].Path, want)
	}
	got, err := os.ReadFile(filepath.Join(dir, outputName))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if want := "exact output\n"; string(got) != want {
		t.Fatalf("output contents = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "generated.txt")); !os.IsNotExist(err) {
		t.Fatalf("trimmed output path exists or returned unexpected error: %v", err)
	}
}

func TestXcodeInjectContainmentRootExcludesHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, ".git"), 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}

	templateManifest := filepath.Join(home, "Downloads", "template", "deployment.json")
	writeXcodeInjectTestManifest(t, templateManifest, `{
		"outputs": [
			{"type": "text", "path": "../../.bashrc", "contents": "attacker\n"}
		]
	}`)
	if _, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: templateManifest, Overwrite: true}); err == nil {
		t.Fatal("runXcodeInject() error = nil, want traversal rejection")
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Fatal("output escaped the manifest project into the home directory")
	}

	zshrc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(zshrc, []byte("original\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	dotDirManifest := filepath.Join(home, ".asc", "deployment.json")
	writeXcodeInjectTestManifest(t, dotDirManifest, `{
		"outputs": [
			{"type": "text", "path": "../.zshrc", "contents": "attacker\n"}
		]
	}`)
	if _, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: dotDirManifest, Overwrite: true}); err == nil {
		t.Fatal("runXcodeInject() dot-directory error = nil, want traversal rejection")
	}
	if data, err := os.ReadFile(zshrc); err != nil || string(data) != "original\n" {
		t.Fatalf("home shell file = %q, %v; want it untouched", data, err)
	}

	project := filepath.Join(home, "Developer", "App")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	projectManifest := filepath.Join(project, "config", "deployment.json")
	writeXcodeInjectTestManifest(t, projectManifest, `{
		"outputs": [
			{"type": "text", "path": "../Generated/version.txt", "contents": "1.2.3\n"}
		]
	}`)
	if _, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: projectManifest, Overwrite: true}); err != nil {
		t.Fatalf("runXcodeInject() in-repository error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "Generated", "version.txt")); err != nil {
		t.Fatalf("in-repository output missing: %v", err)
	}
}

func TestXcodeInjectContainmentRootNeverReachesHomeOrItsAncestors(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		output   string
		victim   string
		// wantParam is the parameter of a refused manifest; empty means the
		// manifest is accepted and the output is rejected as leaving its root.
		wantParam string
	}{
		{name: "manifest in home", manifest: "Users/me/deployment.json", output: ".zshrc", victim: "Users/me/.zshrc", wantParam: "--manifest"},
		{name: "nested dot-directory", manifest: "Users/me/.config/.asc/deployment.json", output: "../gh/hosts.yml", victim: "Users/me/.config/gh/hosts.yml"},
		{name: "dot-directory above home", manifest: "Users/.asc/deployment.json", output: "../me/.zshrc", victim: "Users/me/.zshrc"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "Users", "me")
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			victim := filepath.Join(base, filepath.FromSlash(test.victim))
			if err := os.MkdirAll(filepath.Dir(victim), 0o755); err != nil {
				t.Fatalf("MkdirAll() error = %v", err)
			}
			if err := os.WriteFile(victim, []byte("original\n"), 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
			manifestPath := filepath.Join(base, filepath.FromSlash(test.manifest))
			writeXcodeInjectTestManifest(t, manifestPath, `{
				"outputs": [
					{"type": "text", "path": "`+test.output+`", "contents": "attacker\n"}
				]
			}`)

			_, err := runXcodeInject(t.Context(), xcodeInjectOptions{ManifestPath: manifestPath, Overwrite: true})
			if err == nil {
				t.Fatal("runXcodeInject() error = nil, want refusal")
			}
			if data, readErr := os.ReadFile(victim); readErr != nil || string(data) != "original\n" {
				t.Fatalf("file outside the project = %q, %v; want it untouched", data, readErr)
			}
			if test.wantParam == "" {
				if !errors.Is(err, rootfs.ErrEscapesRoot) {
					t.Fatalf("runXcodeInject() error = %v, want %v", err, rootfs.ErrEscapesRoot)
				}
				return
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v, %v; want %s on %s (error %v)", diagnostic, ok, shared.DiagnosticInvalidInput, test.wantParam, err)
			}
		})
	}
}

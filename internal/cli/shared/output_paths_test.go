package shared

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOutputPathsAliasRefusesPathsThatAreNoFile(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	for _, path := range []string{root, "..", filepath.Join("missing", "..", "..")} {
		if _, err := OutputPathsAlias(filepath.Join(t.TempDir(), "key.pem"), path); err == nil {
			t.Fatalf("OutputPathsAlias(%q) error = nil, want it refused", path)
		}
	}
}

func TestOutputPathsAliasStopsBelowAnUnreadableFolder(t *testing.T) {
	closed := filepath.Join(t.TempDir(), "closed")
	if err := os.MkdirAll(filepath.Join(closed, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(closed, "work"))
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	above := filepath.Join("..", "..")
	if _, err := os.Stat(above); err == nil {
		t.Skip("the folder stays readable for this user")
	}
	if _, err := OutputPathsAlias(filepath.Join(above, "key.pem"), filepath.Join(above, "req.csr")); err == nil {
		t.Fatal("OutputPathsAlias() error = nil, want the paths refused")
	}
}

func TestOutputPathsAliasTouchesNoOtherFile(t *testing.T) {
	for _, test := range []struct {
		name   string
		first  string
		second string
		alias  bool
	}{
		{name: "name of a file beside the missing folder", first: "a/missing/../../key.pem", second: "a/req.csr"},
		{name: "name of no other file", first: "a/missing/../../new.pem", second: "a/req.csr"},
		{name: "second output leaves the missing folder", first: "a/key.pem", second: "a/missing/../../req.csr"},
		{name: "one file through a missing folder", first: "a/missing/../key.pem", second: "b/missing/../../a/key.pem", alias: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			for _, folder := range []string{"a", "b"} {
				if err := os.Mkdir(folder, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			other := filepath.Join("a", "key.pem")
			if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}

			alias, err := OutputPathsAlias(filepath.FromSlash(test.first), filepath.FromSlash(test.second))
			if err != nil || alias != test.alias {
				t.Fatalf("OutputPathsAlias() = %t, %v, want %t", alias, err, test.alias)
			}
			if content, err := os.ReadFile(other); err != nil || string(content) != "keep" {
				t.Fatalf("%s = %q, %v, want it unchanged", other, content, err)
			}
			if entries, err := os.ReadDir("a"); err != nil || len(entries) != 1 {
				t.Fatalf("folder = %v, %v, want no new files", entries, err)
			}
		})
	}
}

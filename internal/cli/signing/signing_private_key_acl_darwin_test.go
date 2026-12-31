//go:build darwin

package signing

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// A folder with an inheritable access list must not make a private key readable
// by other accounts.
func TestSigningPrivateKeysDoNotInheritFolderAccess(t *testing.T) {
	folder := t.TempDir()
	if output, err := exec.Command("/bin/chmod", "+a", "everyone allow read,file_inherit", folder).CombinedOutput(); err != nil {
		t.Skipf("cannot set an access list here: %v (%s)", err, output)
	}
	hasAccessList := func(path string) bool {
		t.Helper()
		listing, err := exec.Command("/bin/ls", "-le", path).CombinedOutput()
		if err != nil {
			t.Fatalf("ls -le %s: %v (%s)", path, err, listing)
		}
		return strings.Contains(string(listing), " allow ")
	}

	paths := []string{filepath.Join(folder, "dist.key"), filepath.Join(folder, "dist.csr"), filepath.Join(folder, "dist.p12")}
	for _, replace := range []bool{false, true} {
		outputs := &signingCertificateOutputs{BasePath: folder}
		defer outputs.Close()
		if err := outputs.Prepare(paths, replace); err != nil {
			t.Fatalf("Prepare(replace=%t) error: %v", replace, err)
		}
		for index, path := range paths {
			if err := outputs.Write(index, []byte("private")); err != nil {
				t.Fatalf("Write(%s, replace=%t) error: %v", path, replace, err)
			}
			if hasAccessList(path) {
				t.Errorf("signing fetch: %s inherited the folder's access list (replace=%t)", filepath.Base(path), replace)
			}
		}
	}

	root, err := rootfs.New(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := writeDecryptedOutputFileInRoot(root, "pulled.p12", []byte("private"), true); err != nil {
		t.Fatal(err)
	}
	if hasAccessList(filepath.Join(folder, "pulled.p12")) {
		t.Error("signing sync pull: the identity inherited the folder's access list")
	}
}

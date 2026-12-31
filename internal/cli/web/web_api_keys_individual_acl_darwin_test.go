//go:build darwin

package web

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebAPIKeysCreateDoesNotInheritReadAccess(t *testing.T) {
	for _, tc := range []struct {
		name, fileName string
		create         func(*testing.T, string)
	}{
		{"individual", "ApiKey_IND-1.p8", testWebAPIKeysCreateIndividualGeneratesAndRegistersP8},
		{"team", "AuthKey_ABC123XYZ.p8", testWebAPIKeysCreateSavesP8AndPrintsMetadata},
	} {
		t.Run(tc.name, func(t *testing.T) { testPrivateKeyDoesNotInheritReadAccess(t, tc.fileName, tc.create) })
	}
}

func testPrivateKeyDoesNotInheritReadAccess(t *testing.T, fileName string, create func(*testing.T, string)) {
	t.Helper()
	directory := t.TempDir()
	output, err := exec.Command("/bin/chmod", "+a", "everyone allow read,file_inherit", directory).CombinedOutput()
	if err != nil {
		t.Fatalf("apply inheritable ACL: %v (%s)", err, strings.TrimSpace(string(output)))
	}
	create(t, directory)
	output, err = exec.Command("/bin/ls", "-le", filepath.Join(directory, fileName)).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect artifact ACL: %v", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasSuffix(fields[0], ":") {
			t.Fatal("private artifact retained an inherited ACL granting read access")
		}
	}
}

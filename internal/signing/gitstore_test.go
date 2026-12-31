package signing

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGitStoreWriteAndReadEncryptedFileRoundTrip(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	relPath := filepath.Join("profiles", "development", "com.example.app.mobileprovision")
	plaintext := []byte("profile-data")
	password := "test-password"

	if err := store.WriteEncryptedFile(relPath, plaintext, password); err != nil {
		t.Fatalf("WriteEncryptedFile: %v", err)
	}

	encryptedPath := filepath.Join(store.LocalDir, relPath+".enc")
	encrypted, err := os.ReadFile(encryptedPath)
	if err != nil {
		t.Fatalf("read encrypted output: %v", err)
	}
	if bytes.Equal(encrypted, plaintext) {
		t.Fatal("encrypted file should not match plaintext bytes")
	}

	got, metadata, err := store.ReadEncryptedFileWithMetadata(relPath, password)
	if err != nil {
		t.Fatalf("ReadEncryptedFileWithMetadata: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted output mismatch: got %q, want %q", got, plaintext)
	}
	if metadata.Version != 0 {
		t.Fatalf("legacy signing asset metadata = %#v", metadata)
	}
}

func TestGitStoreWriteEncryptedFileWithMetadataCreatesExclusivePrivateFile(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	relPath := filepath.Join("identities", "distribution", "ABC.p12")
	metadata := EncryptedFileMetadata{Kind: "pkcs12-identity", Sensitive: true}

	if err := store.WriteEncryptedFileWithMetadata(relPath, []byte("identity"), "password", metadata); err != nil {
		t.Fatalf("WriteEncryptedFileWithMetadata() error = %v", err)
	}
	path := filepath.Join(store.LocalDir, relPath+".enc")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	if err := store.WriteEncryptedFileWithMetadata(relPath, []byte("replacement"), "password", metadata); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("replacement error = %v, want existing-file refusal", err)
	}
	plaintext, gotMetadata, err := store.ReadEncryptedFileWithMetadata(relPath, "password")
	if err != nil {
		t.Fatal(err)
	}
	if string(plaintext) != "identity" || gotMetadata.Kind != "pkcs12-identity" || !gotMetadata.Sensitive {
		t.Fatalf("stored artifact changed: plaintext=%q metadata=%#v", plaintext, gotMetadata)
	}
}

func TestGitStoreWriteEncryptedFileWithMetadataRejectsSymlinkedParent(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(store.LocalDir, "identities")); err != nil {
		t.Fatal(err)
	}
	err := store.WriteEncryptedFileWithMetadata(filepath.Join("identities", "identity.p12"), []byte("secret"), "password", EncryptedFileMetadata{Kind: "pkcs12-identity", Sensitive: true})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error = %v, want symlink refusal", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "identity.p12.enc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write escaped through symlink: %v", err)
	}
}

func TestGitStoreReadEncryptedFileWithMetadataRejectsOversizedArtifact(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	relPath := filepath.Join("identities", "distribution", "ABC.p12")
	path := filepath.Join(store.LocalDir, relPath+".enc")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxEncryptedFileSize + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReadEncryptedFileWithMetadata(relPath, "password"); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("ReadEncryptedFileWithMetadata() error = %v, want size limit", err)
	}
}

func TestGitStoreReusesAndClosesRootAcrossEncryptedFileSizing(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	const relPath = "artifact"
	if err := os.WriteFile(filepath.Join(store.LocalDir, relPath+".enc"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	for range 256 {
		size, err := store.EncryptedFileSize(relPath)
		if err != nil {
			t.Fatal(err)
		}
		if size != 4 {
			t.Fatalf("EncryptedFileSize() = %d, want 4", size)
		}
	}
	if store.root == nil {
		t.Fatal("GitStore did not retain a shared root")
	}
	pinned := *store.root
	if err := store.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if store.root != nil {
		t.Fatal("Cleanup() retained the shared root")
	}
	if opened, err := pinned.OpenRoot(); err == nil {
		_ = opened.Close()
		t.Fatal("Cleanup() left a copied shared root usable")
	}
}

func TestGitStoreReadEncryptedFileWithMetadataCanonicalizesCrossPlatformPath(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	localPath := filepath.Join("identities", "distribution", "ABC.p12")
	encrypted, err := EncryptFile([]byte("identity"), "password", EncryptedFileMetadata{
		Kind:         "pkcs12-identity",
		RelativePath: `identities\distribution\ABC.p12`,
	})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(store.LocalDir, localPath+".enc")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}
	plaintext, metadata, err := store.ReadEncryptedFileWithMetadata(localPath, "password")
	if err != nil {
		t.Fatalf("cross-platform metadata path rejected: %v", err)
	}
	if string(plaintext) != "identity" || canonicalEncryptedRepositoryPath(metadata.RelativePath) != "identities/distribution/ABC.p12" {
		t.Fatalf("plaintext=%q metadata=%#v", plaintext, metadata)
	}
}

func TestGitStoreListEncryptedFilesRejectsLiteralBackslashPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash is a path separator on Windows")
	}
	store := &GitStore{LocalDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(store.LocalDir, `identities\distribution\ABC.p12.enc`), []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ListEncryptedFiles(); err == nil || !strings.Contains(err.Error(), "non-portable backslash") {
		t.Fatalf("ListEncryptedFiles() error = %v", err)
	}
}

func TestGitStoreListEncryptedFilesReturnsPortablePaths(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	encryptedPath := filepath.Join(store.LocalDir, "identities", "distribution", "ABC.p12.enc")
	if err := os.MkdirAll(filepath.Dir(encryptedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(encryptedPath, []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}

	files, err := store.ListEncryptedFiles()
	if err != nil {
		t.Fatalf("ListEncryptedFiles() error = %v", err)
	}
	if got, want := files, []string{"identities/distribution/ABC.p12"}; !slices.Equal(got, want) {
		t.Fatalf("ListEncryptedFiles() = %q, want portable paths %q", got, want)
	}
}

func TestGitStoreListEncryptedFilesRejectsControlAndBidiPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows rejects some control characters at filesystem creation")
	}
	for name, hostile := range map[string]string{
		"newline": "bad\nname.enc",
		"escape":  "bad\x1bname.enc",
		"bidi":    "bad\u202ename.enc",
	} {
		t.Run(name, func(t *testing.T) {
			store := &GitStore{LocalDir: t.TempDir()}
			if err := os.WriteFile(filepath.Join(store.LocalDir, hostile), []byte("ciphertext"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.ListEncryptedFiles(); err == nil || !strings.Contains(err.Error(), "control characters") {
				t.Fatalf("ListEncryptedFiles() error = %v", err)
			}
		})
	}
}

func TestGitStoreWriteEncryptedFileRejectsControlAndBidiPaths(t *testing.T) {
	for name, hostile := range map[string]string{
		"newline": "bad\nname",
		"escape":  "bad\x1bname",
		"bidi":    "bad\u202ename",
	} {
		t.Run(name, func(t *testing.T) {
			store := &GitStore{LocalDir: t.TempDir()}
			relPath := filepath.Join("profiles", "adhoc", hostile+".mobileprovision")
			if err := store.WriteEncryptedFile(relPath, []byte("profile"), "password"); err == nil || !strings.Contains(err.Error(), "control characters") {
				t.Fatalf("WriteEncryptedFile() error = %v, want portable-path refusal", err)
			}
		})
	}
}

func TestGitStoreWriteEncryptedFileRejectsWindowsIncompatiblePaths(t *testing.T) {
	tests := map[string]string{
		"invalid character": "release:adhoc",
		"reserved name":     "CON",
		"reserved stem":     "com1.mobileprovision",
		"trailing dot":      "release.",
		"trailing space":    "release ",
		"nested reserved":   "profiles/NUL/release",
	}
	for name, hostile := range tests {
		t.Run(name, func(t *testing.T) {
			store := &GitStore{LocalDir: t.TempDir()}
			err := store.WriteEncryptedFile(hostile, []byte("profile"), "password")
			if err == nil || !strings.Contains(err.Error(), "Windows-incompatible") {
				t.Fatalf("WriteEncryptedFile() error = %v, want portable-path refusal", err)
			}
			entries, readErr := os.ReadDir(store.LocalDir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("rejected path created repository entries: %v", entries)
			}
		})
	}
}

func TestValidateEncryptedRepositoryPathsRejectsCaseFoldCollisions(t *testing.T) {
	tests := map[string][]string{
		"profile": {
			"profiles/adhoc/Release.mobileprovision",
			"profiles/adhoc/release.mobileprovision",
		},
		"certificate": {
			"certs/distribution/ABC.cer",
			"certs/distribution/abc.cer",
		},
		"identity": {
			"identities/distribution/ABC.p12",
			"identities/distribution/abc.p12",
		},
		"context": {
			"identity-contexts/ABC.json",
			"identity-contexts/abc.json",
		},
		"Unicode simple fold": {
			"profiles/adhoc/K.mobileprovision",
			"profiles/adhoc/\u212A.mobileprovision",
		},
		"Unicode canonical normalization": {
			"profiles/adhoc/r\u00e9lease.mobileprovision",
			"profiles/adhoc/re\u0301lease.mobileprovision",
		},
	}
	const want = "encrypted repository paths collide under Windows Unicode case folding"
	for name, paths := range tests {
		t.Run(name, func(t *testing.T) {
			if err := ValidateEncryptedRepositoryPaths(paths); err == nil || err.Error() != want {
				t.Fatalf("ValidateEncryptedRepositoryPaths() error = %v, want %q", err, want)
			}
		})
	}

	if err := ValidateEncryptedRepositoryPaths([]string{
		"profiles/adhoc/Release.mobileprovision",
		"profiles/adhoc/Release.mobileprovision",
	}); err != nil {
		t.Fatalf("exact duplicate path rejected: %v", err)
	}
}

func TestGitStoreListEncryptedFilesRejectsCaseFoldCollisions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create distinct case-only paths")
	}
	store := &GitStore{LocalDir: t.TempDir()}
	directory := filepath.Join(store.LocalDir, "profiles", "adhoc")
	for _, name := range []string{"Release.mobileprovision.enc", "release.mobileprovision.enc"} {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("ciphertext"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Skip("filesystem cannot create distinct case-only paths")
	}
	if _, err := store.ListEncryptedFiles(); err == nil || err.Error() != "encrypted repository paths collide under Windows Unicode case folding" {
		t.Fatalf("ListEncryptedFiles() error = %v", err)
	}
}

func TestEncryptedRepositoryPathsRejectInvalidUTF8(t *testing.T) {
	invalid := string([]byte{0xff, 'x'})
	if err := validateEncryptedRepositoryPath(invalid); err == nil || err.Error() != "encrypted repository path is not valid UTF-8" {
		t.Fatalf("validateEncryptedRepositoryPath() error = %v", err)
	}

	store := &GitStore{LocalDir: t.TempDir()}
	if err := store.WriteEncryptedFile(invalid, []byte("profile"), "password"); err == nil || err.Error() != "encrypted repository path is not valid UTF-8" {
		t.Fatalf("WriteEncryptedFile() error = %v", err)
	}
	entries, err := os.ReadDir(store.LocalDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid UTF-8 write created repository entries: %v", entries)
	}
}

func TestGitStoreListEncryptedFilesRejectsInvalidUTF8(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose raw invalid UTF-8 path bytes")
	}
	store := &GitStore{LocalDir: t.TempDir()}
	invalid := string([]byte{0xff}) + ".enc"
	if err := os.WriteFile(filepath.Join(store.LocalDir, invalid), []byte("ciphertext"), 0o600); err != nil {
		t.Skipf("filesystem rejects invalid UTF-8 names: %v", err)
	}
	if _, err := store.ListEncryptedFiles(); err == nil || err.Error() != "encrypted repository path is not valid UTF-8" {
		t.Fatalf("ListEncryptedFiles() error = %v", err)
	}
}

func TestValidateEncryptedRepositoryPathAcceptsPortableWindowsNames(t *testing.T) {
	for _, path := range []string{
		"profiles/adhoc/release.mobileprovision",
		"profiles/adhoc/CONTEXT.mobileprovision",
		"profiles/adhoc/COM10.mobileprovision",
		"profiles/adhoc/.hidden.mobileprovision",
		"profiles/adhoc/réléase.mobileprovision",
	} {
		if err := validateEncryptedRepositoryPath(path); err != nil {
			t.Fatalf("validateEncryptedRepositoryPath(%q) error = %v", path, err)
		}
	}
}

func TestGitStoreListEncryptedFilesRejectsSymlinkFileAndDirectory(t *testing.T) {
	for _, directory := range []bool{false, true} {
		name := "file"
		if directory {
			name = "directory"
		}
		t.Run(name, func(t *testing.T) {
			store := &GitStore{LocalDir: t.TempDir()}
			target := t.TempDir()
			link := filepath.Join(store.LocalDir, "identity-contexts")
			if !directory {
				target = filepath.Join(target, "context.enc")
				if err := os.WriteFile(target, []byte("ciphertext"), 0o600); err != nil {
					t.Fatal(err)
				}
				link += ".enc"
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if _, err := store.ListEncryptedFiles(); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("ListEncryptedFiles() error = %v", err)
			}
		})
	}
}

func TestGitStoreWriteEncryptedFileRejectsPathEscape(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}

	err := store.WriteEncryptedFile(filepath.Join("..", "escaped"), []byte("secret"), "test-password")
	if err == nil {
		t.Fatal("expected path escape error, got nil")
	}
	if !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("expected path escape error, got %v", err)
	}
}

func TestGitStoreWriteEncryptedFileRejectsSymlinkedParentDirectory(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	outsideDir := t.TempDir()

	if err := os.Symlink(outsideDir, filepath.Join(store.LocalDir, "linked")); err != nil {
		t.Fatalf("create parent symlink: %v", err)
	}

	err := store.WriteEncryptedFile(filepath.Join("linked", "secret"), []byte("secret"), "test-password")
	if err == nil {
		t.Fatal("expected symlink rejection error, got nil")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}

	_, statErr := os.Stat(filepath.Join(outsideDir, "secret.enc"))
	if statErr == nil {
		t.Fatal("did not expect write through symlinked parent directory")
	}
	if !os.IsNotExist(statErr) {
		t.Fatalf("stat outside write target: %v", statErr)
	}
}

func TestGitStoreWriteEncryptedFileRejectsSymlinkTarget(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "secret.enc")

	if err := os.WriteFile(outsidePath, []byte("original"), 0o600); err != nil {
		t.Fatalf("write outside target: %v", err)
	}
	if err := os.Symlink(outsidePath, filepath.Join(store.LocalDir, "secret.enc")); err != nil {
		t.Fatalf("create file symlink: %v", err)
	}

	err := store.WriteEncryptedFile("secret", []byte("secret"), "test-password")
	if err == nil {
		t.Fatal("expected symlink rejection error, got nil")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}

	got, readErr := os.ReadFile(outsidePath)
	if readErr != nil {
		t.Fatalf("read outside target: %v", readErr)
	}
	if string(got) != "original" {
		t.Fatalf("did not expect write through symlink target, got %q", got)
	}
}

func TestGitStoreReadEncryptedFileRejectsSymlink(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	targetDir := t.TempDir()
	password := "test-password"

	encrypted, err := Encrypt([]byte("secret"), password)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	targetPath := filepath.Join(targetDir, "secret.enc")
	if err := os.WriteFile(targetPath, encrypted, 0o600); err != nil {
		t.Fatalf("write target encrypted file: %v", err)
	}

	linkPath := filepath.Join(store.LocalDir, "secret.enc")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	_, err = store.ReadEncryptedFile("secret", password)
	if err == nil {
		t.Fatal("expected symlink rejection error, got nil")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}
}

func TestGitStoreReadEncryptedFileRejectsSymlinkedParentDirectory(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}
	targetDir := t.TempDir()
	password := "test-password"

	encrypted, err := Encrypt([]byte("secret"), password)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	targetPath := filepath.Join(targetDir, "secret.enc")
	if err := os.WriteFile(targetPath, encrypted, 0o600); err != nil {
		t.Fatalf("write target encrypted file: %v", err)
	}

	if err := os.Symlink(targetDir, filepath.Join(store.LocalDir, "linked")); err != nil {
		t.Fatalf("create parent symlink: %v", err)
	}

	_, err = store.ReadEncryptedFile(filepath.Join("linked", "secret"), password)
	if err == nil {
		t.Fatal("expected symlink rejection error, got nil")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}
}

func TestGitStoreListEncryptedFilesSkipsGitDir(t *testing.T) {
	store := &GitStore{LocalDir: t.TempDir()}

	if err := os.MkdirAll(filepath.Join(store.LocalDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(store.LocalDir, "nested"), 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	write := func(rel string) {
		t.Helper()
		path := filepath.Join(store.LocalDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	write("root.enc")
	write(filepath.Join("nested", "child.enc"))
	write(filepath.Join(".git", "ignored.enc"))

	got, err := store.ListEncryptedFiles()
	if err != nil {
		t.Fatalf("ListEncryptedFiles: %v", err)
	}

	gotSet := map[string]bool{}
	for _, rel := range got {
		gotSet[filepath.ToSlash(rel)] = true
	}

	if !gotSet["root"] {
		t.Fatalf("expected root file in list, got %v", got)
	}
	if !gotSet["nested/child"] {
		t.Fatalf("expected nested file in list, got %v", got)
	}
	if gotSet[".git/ignored"] {
		t.Fatalf("did not expect .git file in list, got %v", got)
	}
}

func TestRedactRepoURLRemovesCredentials(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "token in password position",
			raw:  "https://x-access-token:ghp_SUPERSECRET@github.com/team/certs.git",
			want: "https://%5BREDACTED%5D@github.com/team/certs.git",
		},
		{
			name: "token in user position",
			raw:  "https://ghp_SUPERSECRET@github.com/team/certs.git",
			want: "https://%5BREDACTED%5D@github.com/team/certs.git",
		},
		{
			name: "unparseable userinfo",
			raw:  "https://user:sec ret@github.com/team/certs.git",
			want: "https://[REDACTED]@github.com/team/certs.git",
		},
		{
			name: "scp style remote keeps its user",
			raw:  "git@github.com:team/certs.git",
			want: "git@github.com:team/certs.git",
		},
		{
			name: "scp style remote with credentials",
			raw:  "user:secret@github.com:team/certs.git",
			want: "[REDACTED]@github.com:team/certs.git",
		},
		{
			name: "scp style remote with credentials and a capitalized user",
			raw:  "Deploy:secret@github.com:team/certs.git",
			want: "[REDACTED]@github.com:team/certs.git",
		},
		{
			name: "local file remote with a token query",
			raw:  "file:///tmp/certs.git?access_token=secret",
			want: "file:///tmp/certs.git?access_token=%5BREDACTED%5D",
		},
		{
			name: "no credentials",
			raw:  "https://github.com/team/certs.git",
			want: "https://github.com/team/certs.git",
		},
		{
			name: "local path",
			raw:  "/srv/git/certs.git",
			want: "/srv/git/certs.git",
		},
		{
			name: "unparseable remote with query token",
			raw:  "https://host/%zz?access_token=SECRET",
			want: "https://host/%zz",
		},
		{
			name: "empty",
			raw:  "",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactRepoURL(tt.raw); got != tt.want {
				t.Fatalf("RedactRepoURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestGitStoreCloneErrorRedactsRepositoryCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	binDir := t.TempDir()
	writeTestExecutable(t, filepath.Join(binDir, "git"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")

	store := &GitStore{
		RepoURL:  "https://x-access-token:ghp_SUPERSECRET@github.com/team/certs.git",
		LocalDir: filepath.Join(t.TempDir(), "clone"),
		Branch:   "signing",
	}

	err := store.Clone(context.Background(), false)
	if err == nil {
		t.Fatal("expected clone failure for a missing branch")
	}
	for _, secret := range []string{"ghp_SUPERSECRET", "x-access-token"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("clone error leaks repository credentials: %v", err)
		}
	}
	if !strings.Contains(err.Error(), "github.com/team/certs.git") {
		t.Fatalf("clone error should still name the repository host: %v", err)
	}
	if !strings.Contains(err.Error(), `branch "signing" not found`) {
		t.Fatalf("clone error should still report the missing branch: %v", err)
	}
}

func TestGitStoreCloneReportsGitConfigProbeFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	tests := []struct {
		name        string
		allowCreate bool
	}{
		{name: "pull mode"},
		{name: "push mode", allowCreate: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binDir := t.TempDir()
			callCapture := filepath.Join(t.TempDir(), "git-calls.txt")
			writeTestExecutable(t, filepath.Join(binDir, "git"), `#!/bin/sh
set -eu
printf '%s\n' "$1" >> "$ASC_FAKE_GIT_CALLS"
if [ "$1" = "config" ]; then
  printf 'fatal: bad config line 1 in file .gitconfig\n' >&2
  exit 128
fi
exit 0
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ASC_FAKE_GIT_CALLS", callCapture)
			t.Setenv("GIT_SSH_COMMAND", "")
			t.Setenv("GIT_SSH", "")

			store := &GitStore{
				RepoURL:  "git@github.com:team/certs.git",
				LocalDir: filepath.Join(t.TempDir(), "clone"),
				Branch:   "main",
			}

			err := store.Clone(context.Background(), test.allowCreate)
			if err == nil {
				t.Fatal("expected the Git configuration probe failure to surface")
			}
			if !strings.Contains(err.Error(), "core.sshCommand") {
				t.Fatalf("error = %v, want the Git configuration failure", err)
			}
			if strings.Contains(err.Error(), "not found") {
				t.Fatalf("local Git configuration failure reported as a missing branch: %v", err)
			}

			calls, readErr := os.ReadFile(callCapture)
			if readErr != nil {
				t.Fatalf("read fake git calls: %v", readErr)
			}
			if got := strings.Count(string(calls), "config"); got != 1 {
				t.Fatalf("Git configuration probe ran %d times, want 1: %q", got, calls)
			}
			if strings.Contains(string(calls), "clone") {
				t.Fatalf("clone ran despite an unusable Git configuration: %q", calls)
			}
		})
	}
}

func TestGitStoreGitHelpersUseNonInteractiveExecutables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	binDir := t.TempDir()
	gitCapture := filepath.Join(t.TempDir(), "git-env.txt")
	sshCapture := filepath.Join(t.TempDir(), "ssh-args.txt")

	writeTestExecutable(t, filepath.Join(binDir, "git"), `#!/bin/sh
set -eu
if [ "${1-}" = "config" ]; then
  exit 1
fi
printf '%s|%s\n' "${GIT_TERMINAL_PROMPT-}" "${GIT_SSH_COMMAND-}" >> "$ASC_FAKE_GIT_CAPTURE"
sh -c "$GIT_SSH_COMMAND \"\$@\"" asc-fake-git "$@"
if [ "${1-}" = "status" ]; then
  printf 'clean\n'
fi
`)
	writeTestExecutable(t, filepath.Join(binDir, "ssh"), `#!/bin/sh
set -eu
{
  printf '%s\n' '--call--'
  for arg in "$@"; do
    printf '%s\n' "$arg"
  done
} >> "$ASC_FAKE_SSH_CAPTURE"
`)

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ASC_FAKE_GIT_CAPTURE", gitCapture)
	t.Setenv("ASC_FAKE_SSH_CAPTURE", sshCapture)
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GIT_SSH_COMMAND", "")

	store := &GitStore{}
	if err := store.gitRun(context.Background(), "", "clone", "source", "destination"); err != nil {
		t.Fatalf("gitRun: %v", err)
	}
	output, err := store.gitOutput(context.Background(), "", "status", "--porcelain")
	if err != nil {
		t.Fatalf("gitOutput: %v", err)
	}
	if output != "clean\n" {
		t.Fatalf("gitOutput() = %q, want %q", output, "clean\n")
	}

	gitEnvironment, err := os.ReadFile(gitCapture)
	if err != nil {
		t.Fatalf("read fake git environment: %v", err)
	}
	if got, want := string(gitEnvironment), "0|ssh -o BatchMode=yes\n0|ssh -o BatchMode=yes\n"; got != want {
		t.Fatalf("fake git environment = %q, want %q", got, want)
	}

	sshArguments, err := os.ReadFile(sshCapture)
	if err != nil {
		t.Fatalf("read fake ssh arguments: %v", err)
	}
	wantCalls := "--call--\n-o\nBatchMode=yes\nclone\nsource\ndestination\n" +
		"--call--\n-o\nBatchMode=yes\nstatus\n--porcelain\n"
	if got := string(sshArguments); got != wantCalls {
		t.Fatalf("fake ssh arguments = %q, want %q", got, wantCalls)
	}
}

func TestNewGitCommandSSHSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	tests := []struct {
		name              string
		setup             string
		clone             bool
		wantDefault       bool
		wantLowerPriority bool
	}{
		{name: "GIT_SSH_COMMAND overrides GIT_SSH and core config", setup: "command-precedence", clone: true},
		{name: "GIT_SSH and core config suppress default injection", setup: "ssh-and-core", clone: true, wantLowerPriority: true},
		{name: "global config for clone", setup: "global", clone: true},
		{name: "unconditional global include for clone", setup: "include", clone: true},
		{name: "command config for clone", setup: "command", clone: true},
		{name: "repository config for ls-remote", setup: "repository"},
		{name: "clone ignores local repository config", setup: "local", clone: true, wantDefault: true},
		{name: "clone ignores gitdir conditional config", setup: "conditional", clone: true, wantDefault: true},
		{name: "blank command config overrides global config", setup: "blank-command", clone: true, wantDefault: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			callerRepository := t.TempDir()
			runTestGit(t, "init", "--quiet", callerRepository)

			configuredCapture := filepath.Join(t.TempDir(), "configured-transport.txt")
			configuredTransport := filepath.Join(t.TempDir(), "configured-ssh")
			writeTestExecutable(t, configuredTransport, `#!/bin/sh
set -eu
printf '%s\n' "$@" > "$ASC_CONFIGURED_SSH_CAPTURE"
exit 17
`)
			lowerPriorityCapture := filepath.Join(t.TempDir(), "lower-priority-transport.txt")
			lowerPriorityTransport := filepath.Join(t.TempDir(), "lower-priority-ssh")
			writeTestExecutable(t, lowerPriorityTransport, `#!/bin/sh
set -eu
printf '%s\n' "$@" > "$ASC_LOWER_PRIORITY_SSH_CAPTURE"
exit 17
`)
			binDir := t.TempDir()
			defaultCapture := filepath.Join(t.TempDir(), "default-transport.txt")
			writeTestExecutable(t, filepath.Join(binDir, "ssh"), `#!/bin/sh
set -eu
printf '%s\n' "$@" > "$ASC_DEFAULT_SSH_CAPTURE"
exit 17
`)

			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			t.Setenv("ASC_CONFIGURED_SSH_CAPTURE", configuredCapture)
			t.Setenv("ASC_LOWER_PRIORITY_SSH_CAPTURE", lowerPriorityCapture)
			t.Setenv("ASC_DEFAULT_SSH_CAPTURE", defaultCapture)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "missing-global-config"))
			t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(t.TempDir(), "missing-system-config"))
			t.Setenv("GIT_CONFIG_COUNT", "0")
			t.Setenv("GIT_SSH_COMMAND", "")
			t.Setenv("GIT_SSH", "")
			t.Setenv("GIT_SSH_VARIANT", "ssh")

			switch tt.setup {
			case "command-precedence":
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				runTestGit(t, "config", "--file", globalConfig, "core.sshCommand", lowerPriorityTransport)
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
				t.Setenv("GIT_SSH", lowerPriorityTransport)
				t.Setenv("GIT_SSH_COMMAND", configuredTransport+` --identity 'release key'`)
			case "ssh-and-core":
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				runTestGit(t, "config", "--file", globalConfig, "core.sshCommand", lowerPriorityTransport)
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
				t.Setenv("GIT_SSH", configuredTransport)
			case "global":
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				runTestGit(t, "config", "--file", globalConfig, "core.sshCommand", configuredTransport)
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
			case "include":
				includedConfig := filepath.Join(t.TempDir(), "included-gitconfig")
				runTestGit(t, "config", "--file", includedConfig, "core.sshCommand", configuredTransport)
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				runTestGit(t, "config", "--file", globalConfig, "include.path", includedConfig)
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
			case "command":
				t.Setenv("GIT_CONFIG_COUNT", "1")
				t.Setenv("GIT_CONFIG_KEY_0", "core.sshCommand")
				t.Setenv("GIT_CONFIG_VALUE_0", configuredTransport)
			case "repository", "local":
				runTestGit(t, "-C", callerRepository, "config", "core.sshCommand", configuredTransport)
			case "conditional":
				includedConfig := filepath.Join(t.TempDir(), "included-gitconfig")
				runTestGit(t, "config", "--file", includedConfig, "core.sshCommand", configuredTransport)
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				resolvedCallerRepository, err := filepath.EvalSymlinks(callerRepository)
				if err != nil {
					t.Fatalf("resolve caller repository: %v", err)
				}
				conditionKey := "includeIf.gitdir:" + filepath.ToSlash(resolvedCallerRepository) + "/.path"
				runTestGit(t, "config", "--file", globalConfig, conditionKey, includedConfig)
				preconditionEnvironment := replaceCommandEnvironmentValue(
					standaloneTestGitEnvironment(t), "GIT_CONFIG_GLOBAL", globalConfig, false,
				)
				got := strings.TrimSpace(runTestGitOutput(
					t, preconditionEnvironment, callerRepository, "config", "--get", "core.sshCommand",
				))
				if got != configuredTransport {
					t.Fatalf("conditional core.sshCommand = %q, want %q", got, configuredTransport)
				}
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
			case "blank-command":
				globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
				runTestGit(t, "config", "--file", globalConfig, "core.sshCommand", configuredTransport)
				t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
				t.Setenv("GIT_CONFIG_COUNT", "1")
				t.Setenv("GIT_CONFIG_KEY_0", "core.sshCommand")
				t.Setenv("GIT_CONFIG_VALUE_0", "")
			default:
				t.Fatalf("unknown test setup %q", tt.setup)
			}

			args := []string{"ls-remote", "ssh://git@127.0.0.1:1/repository"}
			if tt.clone {
				args = []string{"clone", "ssh://git@127.0.0.1:1/repository", filepath.Join(t.TempDir(), "clone")}
			}
			cmd, err := newGitCommand(context.Background(), callerRepository, args...)
			if err != nil {
				t.Fatalf("newGitCommand: %v", err)
			}
			if err := cmd.Run(); err == nil {
				t.Fatal("expected fake SSH transport failure")
			}

			selectedCapture := configuredCapture
			if tt.wantDefault {
				selectedCapture = defaultCapture
			} else if tt.wantLowerPriority {
				selectedCapture = lowerPriorityCapture
			}
			selectedArguments, err := os.ReadFile(selectedCapture)
			if err != nil {
				t.Fatalf("read selected SSH transport arguments: %v", err)
			}
			if tt.wantDefault && !strings.Contains(string(selectedArguments), "-o\nBatchMode=yes\n") {
				t.Fatalf("default SSH transport arguments = %q, want BatchMode=yes", selectedArguments)
			}
			for _, capture := range []string{configuredCapture, lowerPriorityCapture, defaultCapture} {
				if capture == selectedCapture {
					continue
				}
				if _, err := os.Stat(capture); err == nil {
					t.Fatalf("unselected SSH transport %q unexpectedly ran", capture)
				} else if !os.IsNotExist(err) {
					t.Fatalf("stat unselected SSH transport %q: %v", capture, err)
				}
			}
		})
	}
}

func TestNewGitCommandFailsClosedWhenSSHConfigLookupFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	binDir := t.TempDir()
	mainCommandCapture := filepath.Join(t.TempDir(), "main-command.txt")
	writeTestExecutable(t, filepath.Join(binDir, "git"), `#!/bin/sh
set -eu
if [ "${1-}" = "config" ]; then
  printf 'invalid git configuration\n' >&2
  exit 2
fi
printf 'invoked\n' > "$ASC_FAKE_GIT_CAPTURE"
`)

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ASC_FAKE_GIT_CAPTURE", mainCommandCapture)
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")

	cmd, err := newGitCommand(context.Background(), "", "clone", "source", "destination")
	if err == nil {
		t.Fatalf("newGitCommand() = %v, want SSH config lookup error", cmd)
	}
	if !strings.Contains(err.Error(), "core.sshCommand") {
		t.Fatalf("newGitCommand() error = %q, want core.sshCommand context", err)
	}
	if _, statErr := os.Stat(mainCommandCapture); !os.IsNotExist(statErr) {
		t.Fatalf("network-capable Git command ran after lookup failure: %v", statErr)
	}
}

func TestNewGitCommandIgnoresInheritedRepositorySelectors(t *testing.T) {
	sentinelRepository := filepath.Join(t.TempDir(), "sentinel")
	targetRepository := filepath.Join(t.TempDir(), "target")
	standaloneEnvironment := standaloneTestGitEnvironment(t)
	runTestGitWithEnvironment(t, standaloneEnvironment, "init", "--quiet", sentinelRepository)
	runTestGitWithEnvironment(t, standaloneEnvironment, "init", "--quiet", targetRepository)

	globalConfig := filepath.Join(t.TempDir(), "global-config")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(t.TempDir(), "missing-system-config"))
	t.Setenv("GIT_DIR", filepath.Join(sentinelRepository, ".git"))
	t.Setenv("GIT_WORK_TREE", sentinelRepository)
	t.Setenv("GIT_COMMON_DIR", filepath.Join(sentinelRepository, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(sentinelRepository, ".git", "index"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(sentinelRepository, ".git", "objects"))
	t.Setenv("GIT_SSH", "/opt/team/bin/ssh-wrapper")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")

	cmd, err := newGitCommand(context.Background(), targetRepository, "config", "core.testMarker", "target-command")
	if err != nil {
		t.Fatalf("newGitCommand: %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("run Git command: %v", err)
	}

	targetValue, targetConfigured := standaloneTestGitConfigValue(t, standaloneEnvironment, targetRepository, "core.testMarker")
	if !targetConfigured || targetValue != "target-command" {
		t.Errorf("target core.testMarker = %q, configured = %t; want target-command in target repository", targetValue, targetConfigured)
	}
	sentinelValue, sentinelConfigured := standaloneTestGitConfigValue(t, standaloneEnvironment, sentinelRepository, "core.testMarker")
	if sentinelConfigured {
		t.Errorf("sentinel core.testMarker = %q; inherited repository selectors redirected Git", sentinelValue)
	}
	if _, ok := commandEnvironmentValue(cmd.Env, "GIT_DIR", false); ok {
		t.Error("GIT_DIR unexpectedly remained in command environment")
	}
}

func TestNewGitCommandScrubsSigningSyncPasswordsFromGitAndHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}
	binDir := t.TempDir()
	hook := filepath.Join(binDir, "fake-hook")
	capture := filepath.Join(t.TempDir(), "hook-environment.txt")
	writeTestExecutable(t, hook, `#!/bin/sh
set -eu
if [ -n "${ASC_SIGNING_SYNC_PASSWORD-}" ] || [ -n "${ASC_PRIVATE_KEY-}" ] || [ -n "${ASC_PRIVATE_KEY_B64-}" ] || [ -n "${ASC_BEARER_TOKEN-}" ] || [ -n "${ASC_BEARER_TOKEN_COMMAND-}" ] || [ -n "${ASC_WEB_SESSION-}" ] || [ -n "${ASC_WEB_BROKER_TOKEN-}" ] || [ -n "${ASC_STOREKIT_PRIVATE_KEY-}" ] || [ -n "${ASC_ADS_CLIENT_SECRET-}" ]; then
  exit 41
fi
printf '%s' "$ASC_GIT_REQUIRED_CANARY" > "$ASC_FAKE_GIT_CAPTURE"
`)
	writeTestExecutable(t, filepath.Join(binDir, "git"), `#!/bin/sh
set -eu
"$ASC_FAKE_GIT_HOOK"
`)

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ASC_SIGNING_SYNC_PASSWORD", "CANARY-NEW-PASSWORD")
	t.Setenv("ASC_PRIVATE_KEY", "CANARY-PRIVATE-KEY")
	t.Setenv("ASC_PRIVATE_KEY_B64", "CANARY-PRIVATE-KEY-B64")
	t.Setenv("ASC_BEARER_TOKEN", "CANARY-BEARER")
	t.Setenv("ASC_BEARER_TOKEN_COMMAND", "CANARY-BEARER-CMD")
	t.Setenv("ASC_WEB_SESSION", "CANARY-WEB-SESSION")
	t.Setenv("ASC_WEB_BROKER_TOKEN", "CANARY-WEB-BROKER")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY", "CANARY-STOREKIT")
	t.Setenv("ASC_ADS_CLIENT_SECRET", "CANARY-ADS")
	t.Setenv("ASC_GIT_REQUIRED_CANARY", "required-environment-preserved")
	t.Setenv("ASC_FAKE_GIT_CAPTURE", capture)
	t.Setenv("ASC_FAKE_GIT_HOOK", hook)

	cmd, err := newGitCommand(context.Background(), "", "status")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("fake Git/hook rejected environment: %v", err)
	}
	got, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "required-environment-preserved" {
		t.Fatalf("required environment = %q", got)
	}
}

func TestRunTestGitIsolatesRepositoryEnvironment(t *testing.T) {
	sentinelRepository := filepath.Join(t.TempDir(), "sentinel")
	targetRepository := filepath.Join(t.TempDir(), "target")
	standaloneEnvironment := standaloneTestGitEnvironment(t)
	runTestGitWithEnvironment(t, standaloneEnvironment, "init", "--quiet", sentinelRepository)
	runTestGitWithEnvironment(t, standaloneEnvironment, "init", "--quiet", targetRepository)

	t.Setenv("GIT_DIR", filepath.Join(sentinelRepository, ".git"))
	t.Setenv("GIT_WORK_TREE", sentinelRepository)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "missing-global-config"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(t.TempDir(), "missing-system-config"))
	t.Setenv("HOME", t.TempDir())
	runTestGit(t, "-C", targetRepository, "config", "core.sshCommand", "target-command")

	targetValue, targetConfigured := standaloneTestGitConfigValue(t, standaloneEnvironment, targetRepository, "core.sshCommand")
	if !targetConfigured || targetValue != "target-command" {
		t.Errorf("target core.sshCommand = %q, configured = %t; want target-command in target repository", targetValue, targetConfigured)
	}
	sentinelValue, sentinelConfigured := standaloneTestGitConfigValue(t, standaloneEnvironment, sentinelRepository, "core.sshCommand")
	if sentinelConfigured {
		t.Fatalf("sentinel core.sshCommand = %q; inherited repository selectors escaped test isolation", sentinelValue)
	}
}

func TestGitCommandEnvironmentSelection(t *testing.T) {
	customCommand := `team-ssh-wrapper --identity '/tmp/release key' -o BatchMode=no`
	tests := []struct {
		name                     string
		goos                     string
		environment              []string
		coreSSHCommandConfigured bool
		want                     []string
	}{
		{
			name: "preserves explicit command byte for byte",
			goos: "linux",
			environment: []string{
				"PATH=/usr/bin",
				"GIT_TERMINAL_PROMPT=1",
				"GIT_TERMINAL_PROMPT=true",
				"GIT_SSH_COMMAND=" + customCommand,
			},
			want: []string{"PATH=/usr/bin", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=" + customCommand},
		},
		{
			name: "preserves GIT_SSH after blank command",
			goos: "linux",
			environment: []string{
				"PATH=/usr/bin",
				"GIT_TERMINAL_PROMPT=1",
				"GIT_SSH_COMMAND= \t",
				"GIT_SSH=/opt/team/bin/ssh-wrapper",
			},
			want: []string{"PATH=/usr/bin", "GIT_SSH=/opt/team/bin/ssh-wrapper", "GIT_TERMINAL_PROMPT=0"},
		},
		{
			name:        "defaults missing SSH settings",
			goos:        "linux",
			environment: []string{"PATH=/usr/bin"},
			want:        []string{"PATH=/usr/bin", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"},
		},
		{
			name:        "defaults blank SSH settings",
			goos:        "linux",
			environment: []string{"PATH=/usr/bin", "GIT_SSH_COMMAND= \t", "GIT_SSH= "},
			want:        []string{"PATH=/usr/bin", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"},
		},
		{
			name:                     "configured core command suppresses default",
			goos:                     "linux",
			environment:              []string{"PATH=/usr/bin"},
			coreSSHCommandConfigured: true,
			want:                     []string{"PATH=/usr/bin", "GIT_TERMINAL_PROMPT=0"},
		},
		{
			name: "Windows matches command keys case insensitively",
			goos: "windows",
			environment: []string{
				"PATH=C:\\Windows\\System32",
				"git_terminal_prompt=1",
				`git_ssh_command=team-ssh-wrapper --identity 'release key'`,
			},
			want: []string{
				"PATH=C:\\Windows\\System32",
				"GIT_TERMINAL_PROMPT=0",
				`GIT_SSH_COMMAND=team-ssh-wrapper --identity 'release key'`,
			},
		},
		{
			name: "Windows preserves mixed-case GIT_SSH",
			goos: "windows",
			environment: []string{
				"PATH=C:\\Windows\\System32",
				"git_terminal_prompt=1",
				"git_ssh_command= ",
				`git_ssh=C:\tools\team-ssh.exe`,
			},
			want: []string{
				"PATH=C:\\Windows\\System32",
				`git_ssh=C:\tools\team-ssh.exe`,
				"GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "POSIX keeps differently cased keys",
			goos: "linux",
			environment: []string{
				"PATH=/usr/bin",
				"git_terminal_prompt=1",
				"git_ssh_command=team-ssh-wrapper",
			},
			want: []string{
				"PATH=/usr/bin",
				"git_terminal_prompt=1",
				"git_ssh_command=team-ssh-wrapper",
				"GIT_TERMINAL_PROMPT=0",
				"GIT_SSH_COMMAND=ssh -o BatchMode=yes",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gitCommandEnvironmentWithConfig(tt.environment, tt.goos, tt.coreSSHCommandConfigured)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("gitCommandEnvironmentWithConfig() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGitEnvironmentWithoutRepositorySelectorsMatchesWindowsKeysCaseInsensitively(t *testing.T) {
	environment := gitEnvironmentWithoutRepositorySelectors([]string{
		"PATH=C:\\Windows\\System32",
		`git_dir=C:\sensitive\repo\.git`,
		`Git_Work_Tree=C:\sensitive\repo`,
		`GIT_COMMON_DIR=C:\sensitive\repo\.git`,
		`GIT_CONFIG_GLOBAL=C:\config\gitconfig`,
		`GIT_SSH=C:\tools\team-ssh.exe`,
	}, "windows")
	want := []string{
		"PATH=C:\\Windows\\System32",
		`GIT_CONFIG_GLOBAL=C:\config\gitconfig`,
		`GIT_SSH=C:\tools\team-ssh.exe`,
	}
	if !slices.Equal(environment, want) {
		t.Fatalf("gitEnvironmentWithoutRepositorySelectors() = %v, want %v", environment, want)
	}
}

func TestGitEnvironmentWithoutSigningSyncPasswordsMatchesWindowsKeysCaseInsensitively(t *testing.T) {
	environment := gitEnvironmentWithoutCredentials([]string{
		"PATH=C:\\Windows\\System32",
		"asc_signing_sync_password=NEW-CANARY",
		"asc_web_password=apple-id-password",
		"ASC_WEB_SECURITY_KEY_PIN=1234",
		`GIT_CONFIG_GLOBAL=C:\config\gitconfig`,
	})
	want := []string{
		"PATH=C:\\Windows\\System32",
		`GIT_CONFIG_GLOBAL=C:\config\gitconfig`,
	}
	if !slices.Equal(environment, want) {
		t.Fatalf("gitEnvironmentWithoutCredentials() = %v, want %v", environment, want)
	}
}

func writeTestExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func runTestGit(t *testing.T, args ...string) {
	t.Helper()
	runTestGitWithEnvironment(t, standaloneTestGitEnvironment(t), args...)
}

func standaloneTestGitEnvironment(t *testing.T) []string {
	t.Helper()
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + filepath.Join(t.TempDir(), "missing-global-config"),
		"GIT_CONFIG_SYSTEM=" + filepath.Join(t.TempDir(), "missing-system-config"),
	}
}

func runTestGitWithEnvironment(t *testing.T, environment []string, args ...string) {
	t.Helper()
	runTestGitOutput(t, environment, t.TempDir(), args...)
}

func TestRunTestGitOutputSeparatesStandardError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executable scripts require a POSIX shell")
	}

	binDir := t.TempDir()
	writeTestExecutable(t, filepath.Join(binDir, "git"), `#!/bin/sh
printf 'configured transport\n'
printf 'warning: diagnostic only\n' >&2
`)
	t.Setenv("PATH", binDir)
	environment := replaceCommandEnvironmentValue(standaloneTestGitEnvironment(t), "PATH", binDir, false)
	if got := runTestGitOutput(t, environment, t.TempDir(), "config", "--get", "core.sshCommand"); got != "configured transport\n" {
		t.Fatalf("runTestGitOutput() = %q, want stdout only", got)
	}
}

func runTestGitOutput(t *testing.T, environment []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = environment
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String()
}

func standaloneTestGitConfigValue(t *testing.T, environment []string, repository, key string) (string, bool) {
	t.Helper()
	cmd := exec.Command("git", "--git-dir", filepath.Join(repository, ".git"), "config", "--get", key)
	cmd.Dir = t.TempDir()
	cmd.Env = environment
	output, err := cmd.Output()
	if err == nil {
		return strings.TrimSpace(string(output)), true
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
		return "", false
	}
	t.Fatalf("standalone git config --get %s: %v", key, err)
	return "", false
}

func TestGitStoreCloneRedactsRepositoryCredentialsInGitOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "missing-global-config"))
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	stderrFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	originalStderr := os.Stderr
	os.Stderr = stderrFile
	t.Cleanup(func() { os.Stderr = originalStderr })

	store := &GitStore{
		RepoURL:  "https://TOKENVALUE@127.0.0.1:1/team/certs.git?private_token=SECRETVALUE",
		LocalDir: filepath.Join(t.TempDir(), "clone"),
	}
	if err := store.Clone(context.Background(), false); err == nil {
		t.Fatal("expected clone of an unreachable remote to fail")
	}
	os.Stderr = originalStderr

	output, err := os.ReadFile(stderrFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRETVALUE", "TOKENVALUE"} {
		if strings.Contains(string(output), secret) {
			t.Fatalf("git output leaks repository credentials: %q", output)
		}
	}
	if !strings.Contains(string(output), "fatal: unable to access") {
		t.Fatalf("git output lost its failure line: %q", output)
	}
}

func TestRepoRedactingWriterRedactsSecretsSplitAcrossWrites(t *testing.T) {
	var output bytes.Buffer
	writer := newRepoRedactingWriter(&output, "https://user:pa%2Fss@example.com/certs.git?private_token=SECRETVALUE&ok=1")
	for _, chunk := range []string{"Receiving 1%\rReceiving 2% pa/", "ss\nfatal: x?private_tok", "en=SECRET", "VALUE: no", "t found\npa%2Fss tail"} {
		if _, err := writer.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	want := "Receiving 1%\rReceiving 2% [REDACTED]\nfatal: x?private_token=[REDACTED]: not found\n[REDACTED] tail"
	if output.String() != want {
		t.Fatalf("output = %q, want %q", output.String(), want)
	}
}

func TestRepoRedactingWriterRedactsShortCredentialsOnlyInPlace(t *testing.T) {
	var output bytes.Buffer
	writer := newRepoRedactingWriter(&output, "https://u:ab@example.com/certs.git?token=xy")
	if _, err := writer.Write([]byte("fatal: 'https://u:ab@host/certs.git?token=xy/' abxy\n")); err != nil {
		t.Fatal(err)
	}
	want := "fatal: 'https://u:[REDACTED]@host/certs.git?token=[REDACTED]/' abxy\n"
	if output.String() != want {
		t.Fatalf("output = %q, want %q", output.String(), want)
	}
}

func TestGitStoreRejectsOptionLikeRepoURLAndBranch(t *testing.T) {
	store := &GitStore{
		RepoURL:  "--upload-pack=touch /tmp/pwn",
		Branch:   "main",
		LocalDir: t.TempDir(),
	}
	if err := store.Clone(context.Background(), false); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("Clone(option-like RepoURL) = %v, want '-' rejection", err)
	}

	store = &GitStore{
		RepoURL:  "https://example.com/repo.git",
		Branch:   "--exec=touch /tmp/pwn",
		LocalDir: t.TempDir(),
	}
	if err := store.Clone(context.Background(), false); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("Clone(option-like Branch) = %v, want '-' rejection", err)
	}
	if err := store.CommitAndPush(context.Background(), "msg"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("CommitAndPush(option-like Branch) = %v, want '-' rejection", err)
	}
}

func TestGitStorePublishesTheSelectedBranch(t *testing.T) {
	environment := standaloneTestGitEnvironment(t)
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	for _, test := range []struct {
		name, branch, published string
		unchanged               bool
		wantErr                 string
	}{
		{name: "full ref of an existing branch", branch: "refs/heads/main", published: "main"},
		{name: "new branch without a changed file", branch: "staging", published: "staging", unchanged: true},
		{name: "new branch with the name of a directory", branch: "certs", published: "certs"},
		{name: "tag", branch: "v1", wantErr: `"v1" is not a branch`},
		{name: "commit", branch: "origin/main~0", wantErr: `"origin/main~0" is not a branch`},
		{name: "other ref", branch: "refs/tags/v1", wantErr: `"refs/tags/v1" is not a branch`},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteDir := filepath.Join(t.TempDir(), "remote.git")
			runTestGitWithEnvironment(t, environment, "init", "--quiet", "--bare", "--initial-branch=main", remoteDir)
			// A background cleanup of the remote would race with its removal.
			runTestGitWithEnvironment(t, environment, "--git-dir", remoteDir, "config", "receive.autogc", "false")
			push := func(branch, path string) error {
				store := &GitStore{RepoURL: remoteDir, LocalDir: filepath.Join(t.TempDir(), "clone"), Branch: branch}
				t.Cleanup(func() { _ = store.Cleanup() })
				if err := store.Clone(context.Background(), true); err != nil {
					return err
				}
				if path != "" {
					if err := store.WriteEncryptedFile(path, []byte("certificate"), "password"); err != nil {
						t.Fatal(err)
					}
				}
				return store.CommitAndPush(context.Background(), "Update signing assets")
			}
			if err := push("main", "certs/one.cer"); err != nil {
				t.Fatal(err)
			}
			runTestGitWithEnvironment(t, environment, "--git-dir", remoteDir, "tag", "v1", "main")
			path := "certs/two.cer"
			if test.unchanged {
				path = ""
			}
			err := push(test.branch, path)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("push error = %v, want %q", err, test.wantErr)
				}
				if test.branch == "v1" {
					existing := &GitStore{RepoURL: remoteDir, LocalDir: filepath.Join(t.TempDir(), "clone"), Branch: test.branch}
					if err := existing.CloneExistingBranch(context.Background()); err == nil || !strings.Contains(err.Error(), test.wantErr) {
						t.Fatalf("CloneExistingBranch() error = %v, want %q", err, test.wantErr)
					}
					reader := &GitStore{RepoURL: remoteDir, LocalDir: filepath.Join(t.TempDir(), "clone"), Branch: "refs/heads/v1"}
					if err := reader.Clone(context.Background(), false); err == nil || !strings.Contains(err.Error(), "is not a branch") {
						t.Fatalf("Clone() of a missing branch with the name of a tag = %v, want a refusal", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "certs/one.cer.enc"
			if !test.unchanged {
				want += "\ncerts/two.cer.enc"
			}
			got := runTestGitOutput(t, environment, remoteDir, "ls-tree", "-r", "--name-only", "refs/heads/"+test.published)
			if strings.TrimSpace(got) != want {
				t.Fatalf("published files = %q, want %q", got, want)
			}
		})
	}
}

func TestGitStoreCommitsWithoutAGitIdentity(t *testing.T) {
	environment := standaloneTestGitEnvironment(t)
	remoteDir := filepath.Join(t.TempDir(), "remote.git")
	runTestGitWithEnvironment(t, environment, "init", "--quiet", "--bare", "--initial-branch=main", remoteDir)
	globalConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(globalConfig, []byte("[user]\n\tuseConfigOnly = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	for _, key := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	store := &GitStore{RepoURL: remoteDir, LocalDir: filepath.Join(t.TempDir(), "clone"), Branch: "main"}
	t.Cleanup(func() { _ = store.Cleanup() })
	if err := store.Clone(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteEncryptedFile("certs/distribution/one.cer", []byte("certificate"), "password"); err != nil {
		t.Fatal(err)
	}
	if err := store.CommitAndPush(context.Background(), "Update signing assets"); err != nil {
		t.Fatalf("CommitAndPush() error = %v, want the artifacts published", err)
	}
	runTestGitWithEnvironment(t, environment, "--git-dir", remoteDir, "rev-parse", "--verify", "main")
}

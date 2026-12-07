package web

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

type passwordMetadataKeyring struct {
	keyring.Keyring
	getCalls      int
	metadataCalls int
	metadataKey   string
}

func (kr *passwordMetadataKeyring) Get(key string) (keyring.Item, error) {
	kr.getCalls++
	return kr.Keyring.Get(key)
}

func (kr *passwordMetadataKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	kr.metadataCalls++
	kr.metadataKey = key
	return keyring.Metadata{}, nil
}

func useTestPasswordKeyring(t *testing.T) keyring.Keyring {
	t.Helper()

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	kr := keyring.NewArrayKeyring(nil)
	originalOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		return kr, nil
	}
	t.Cleanup(func() {
		passwordKeyringOpen = originalOpen
	})
	return kr
}

func TestStoredWebPasswordRoundTripNormalizesAppleID(t *testing.T) {
	kr := useTestPasswordKeyring(t)

	if err := StorePassword(" User@Example.COM ", " secret "); err != nil {
		t.Fatalf("StorePassword() error = %v", err)
	}

	password, ok, err := LoadPassword("user@example.com")
	if err != nil {
		t.Fatalf("LoadPassword() error = %v", err)
	}
	if !ok {
		t.Fatal("LoadPassword() ok = false, want true")
	}
	if password != " secret " {
		t.Fatalf("LoadPassword() password = %q, want %q", password, " secret ")
	}

	keys, err := kr.Keys()
	if err != nil {
		t.Fatalf("Keys() error = %v", err)
	}
	if len(keys) != 1 || keys[0] != webPasswordKeyPrefix+"user@example.com" {
		t.Fatalf("stored keys = %v, want normalized account key", keys)
	}
}

func TestStoredWebPasswordsAreIsolatedAndDeletable(t *testing.T) {
	useTestPasswordKeyring(t)

	if err := StorePassword("one@example.com", "one-secret"); err != nil {
		t.Fatalf("StorePassword(one) error = %v", err)
	}
	if err := StorePassword("two@example.com", "two-secret"); err != nil {
		t.Fatalf("StorePassword(two) error = %v", err)
	}
	if err := DeletePassword("one@example.com"); err != nil {
		t.Fatalf("DeletePassword() error = %v", err)
	}

	if _, ok, err := LoadPassword("one@example.com"); err != nil || ok {
		t.Fatalf("LoadPassword(one) = (_, %v, %v), want (_, false, nil)", ok, err)
	}
	if password, ok, err := LoadPassword("two@example.com"); err != nil || !ok || password != "two-secret" {
		t.Fatalf("LoadPassword(two) = (%q, %v, %v), want (%q, true, nil)", password, ok, err, "two-secret")
	}

	if err := DeleteAllPasswords(); err != nil {
		t.Fatalf("DeleteAllPasswords() error = %v", err)
	}
	if _, ok, err := LoadPassword("two@example.com"); err != nil || ok {
		t.Fatalf("LoadPassword(two) after delete all = (_, %v, %v), want (_, false, nil)", ok, err)
	}
}

func TestStoredWebPasswordExistsReportsPresence(t *testing.T) {
	useTestPasswordKeyring(t)

	if err := StorePassword("user@example.com", "secret"); err != nil {
		t.Fatalf("StorePassword() error = %v", err)
	}
	exists, err := PasswordStored("user@example.com")
	if err != nil {
		t.Fatalf("PasswordStored() error = %v", err)
	}
	if !exists {
		t.Fatal("PasswordStored() = false, want true")
	}
}

func TestStoredWebPasswordExistsUsesMetadataWithoutLoadingSecret(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	kr := &passwordMetadataKeyring{}
	originalOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) { return kr, nil }
	t.Cleanup(func() { passwordKeyringOpen = originalOpen })

	exists, err := PasswordStored(" User@Example.COM ")
	if err != nil {
		t.Fatalf("PasswordStored() error = %v", err)
	}
	if !exists {
		t.Fatal("PasswordStored() = false, want true")
	}
	if kr.getCalls != 0 || kr.metadataCalls != 1 {
		t.Fatalf("keyring calls = (Get %d, GetMetadata %d), want (0, 1)", kr.getCalls, kr.metadataCalls)
	}
	if kr.metadataKey != webPasswordKeyPrefix+"user@example.com" {
		t.Fatalf("metadata key = %q, want normalized account key", kr.metadataKey)
	}
}

func TestStoredWebPasswordHonorsKeychainBypass(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	originalOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		t.Fatal("password keyring should not be opened while keychain is bypassed")
		return nil, nil
	}
	t.Cleanup(func() {
		passwordKeyringOpen = originalOpen
	})

	if _, ok, err := LoadPassword("user@example.com"); err != nil || ok {
		t.Fatalf("LoadPassword() = (_, %v, %v), want (_, false, nil)", ok, err)
	}
	if err := StorePassword("user@example.com", "secret"); !errors.Is(err, ErrPasswordStoreUnavailable) {
		t.Fatalf("StorePassword() error = %v, want ErrPasswordStoreUnavailable", err)
	}
	if err := DeletePassword("user@example.com"); !errors.Is(err, ErrPasswordStoreUnavailable) {
		t.Fatalf("DeletePassword() error = %v, want ErrPasswordStoreUnavailable", err)
	}
	if err := DeleteAllPasswords(); !errors.Is(err, ErrPasswordStoreUnavailable) {
		t.Fatalf("DeleteAllPasswords() error = %v, want ErrPasswordStoreUnavailable", err)
	}
}

type failingPasswordKeyring struct {
	keyring.Keyring
	err error
}

func (kr failingPasswordKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{}, kr.err
}

func (kr failingPasswordKeyring) Set(keyring.Item) error {
	return kr.err
}

func TestStoredWebPasswordWrapsInteractionNotAllowed(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	originalOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		return failingPasswordKeyring{err: errors.New("SecItemCopyMatching failed (-25308)")}, nil
	}
	t.Cleanup(func() { passwordKeyringOpen = originalOpen })

	_, ok, err := LoadPassword("user@example.com")
	if ok || !errors.Is(err, auth.ErrKeychainInteractionNotAllowed) || !strings.Contains(err.Error(), "run `asc web auth login` once in Terminal") {
		t.Fatalf("LoadPassword() = (_, %v, %v), want false with ErrKeychainInteractionNotAllowed naming asc web auth login", ok, err)
	}

	err = StorePassword("user@example.com", "secret")
	if !errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		t.Fatalf("StorePassword() error = %v, want ErrKeychainInteractionNotAllowed", err)
	}
}

type blockingPasswordKeyring struct {
	keyring.Keyring
	onGet func()
}

func (kr *blockingPasswordKeyring) Get(key string) (keyring.Item, error) {
	if kr.onGet != nil {
		kr.onGet()
	}
	return kr.Keyring.Get(key)
}

func TestPasswordStoreSerializesConcurrentKeyringOperations(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	lockRoot := t.TempDir()
	origLockRoot := sessionSharedLockRoot
	sessionSharedLockRoot = func() string { return lockRoot }
	t.Cleanup(func() { sessionSharedLockRoot = origLockRoot })

	underlying := keyring.NewArrayKeyring([]keyring.Item{
		{Key: webPasswordKeyPrefix + "user@example.com", Data: []byte("secret")},
	})

	var active atomic.Int32
	var maxActive atomic.Int32
	recordEnter := func() {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
	}

	origOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		return &blockingPasswordKeyring{
			Keyring: underlying,
			onGet:   recordEnter,
		}, nil
	}
	t.Cleanup(func() { passwordKeyringOpen = origOpen })

	const workers = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			password, ok, err := LoadPassword("user@example.com")
			if err != nil {
				errs <- err
				return
			}
			if !ok || password != "secret" {
				errs <- errors.New("unexpected password load result")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent LoadPassword() error = %v", err)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent keyring operations = %d, want 1", got)
	}
}

func TestPasswordStoreFailsClosedWhenLockUnavailable(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	origOpen := passwordKeyringOpen
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		t.Fatal("passwordKeyringOpen must not run when password-store lock is unavailable")
		return nil, nil
	}
	t.Cleanup(func() { passwordKeyringOpen = origOpen })

	origRoot := sessionSharedLockRoot
	sessionSharedLockRoot = func() string { return "" }
	t.Cleanup(func() { sessionSharedLockRoot = origRoot })

	if _, _, err := LoadPassword("user@example.com"); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("LoadPassword() with empty lock root = %v, want errPasswordStoreLockUnavailable", err)
	}
	if _, err := PasswordStored("user@example.com"); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("PasswordStored() with empty lock root = %v, want errPasswordStoreLockUnavailable", err)
	}
	if err := StorePassword("user@example.com", "secret"); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("StorePassword() with empty lock root = %v, want errPasswordStoreLockUnavailable", err)
	}
	if err := DeletePassword("user@example.com"); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("DeletePassword() with empty lock root = %v, want errPasswordStoreLockUnavailable", err)
	}
	if err := DeleteAllPasswords(); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("DeleteAllPasswords() with empty lock root = %v, want errPasswordStoreLockUnavailable", err)
	}

	lockRoot := t.TempDir()
	sessionSharedLockRoot = func() string { return lockRoot }
	lockPath := filepath.Join(lockRoot, sessionSharedLockDirName(), "password-store.lock")
	release, ok := acquireSharedSessionLockFile(lockPath)
	if !ok {
		t.Fatal("expected external lock acquisition to succeed")
	}
	defer release()

	origWait := sessionLockWaitTimeout
	origPoll := sessionLockPollInterval
	sessionLockWaitTimeout = 25 * time.Millisecond
	sessionLockPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		sessionLockWaitTimeout = origWait
		sessionLockPollInterval = origPoll
	})

	if err := StorePassword("user@example.com", "secret"); !errors.Is(err, errPasswordStoreLockUnavailable) {
		t.Fatalf("StorePassword() while lock held = %v, want errPasswordStoreLockUnavailable", err)
	}
}

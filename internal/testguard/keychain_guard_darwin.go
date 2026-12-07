//go:build darwin && cgo

package testguard

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

typedef struct {
    OSStatus status;
    Boolean previous;
    Boolean captured;
} ASCKeychainInteractionState;

static ASCKeychainInteractionState asc_keychain_set_interaction_allowed(Boolean allowed) {
    ASCKeychainInteractionState state = { errSecSuccess, true, false };
    Boolean previous = true;
    OSStatus get_status = SecKeychainGetUserInteractionAllowed(&previous);
    if (get_status != errSecSuccess) {
        state.status = get_status;
        return state;
    }
    state.previous = previous;
    state.captured = true;
    if (previous == allowed) {
        return state;
    }
    state.status = SecKeychainSetUserInteractionAllowed(allowed);
    return state;
}

static OSStatus asc_keychain_restore_interaction_allowed(Boolean previous) {
    return SecKeychainSetUserInteractionAllowed(previous);
}

// Returns the OSStatus from SecItemCopyMatching only when user interaction is
// currently suppressed (allowed == false); returns errSecSuccess otherwise.
static OSStatus asc_keychain_probe_suppressed_get(
    const char *service,
    const char *account,
    const char *keychain_path
) {
    Boolean allowed = true;
    if (SecKeychainGetUserInteractionAllowed(&allowed) != errSecSuccess || allowed) {
        return errSecSuccess;
    }

    CFStringRef cf_service = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
    CFStringRef cf_account = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
    if (cf_service == NULL || cf_account == NULL) {
        if (cf_service != NULL) CFRelease(cf_service);
        if (cf_account != NULL) CFRelease(cf_account);
        return errSecAllocate;
    }

    SecKeychainRef custom_kc = NULL;
    CFArrayRef search_list = NULL;
    if (keychain_path != NULL && keychain_path[0] != '\0') {
        if (SecKeychainOpen(keychain_path, &custom_kc) == errSecSuccess && custom_kc != NULL) {
            const void *vals[] = { custom_kc };
            search_list = CFArrayCreate(NULL, vals, 1, &kCFTypeArrayCallBacks);
        }
    }

    CFMutableDictionaryRef query = CFDictionaryCreateMutable(
        NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks
    );
    if (query == NULL) {
        if (search_list != NULL) CFRelease(search_list);
        if (custom_kc != NULL) CFRelease(custom_kc);
        CFRelease(cf_service);
        CFRelease(cf_account);
        return errSecAllocate;
    }

    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, cf_service);
    CFDictionarySetValue(query, kSecAttrAccount, cf_account);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    if (search_list != NULL) {
        CFDictionarySetValue(query, kSecMatchSearchList, search_list);
    }

    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query, &result);
    if (result != NULL) CFRelease(result);
    CFRelease(query);
    if (search_list != NULL) CFRelease(search_list);
    if (custom_kc != NULL) CFRelease(custom_kc);
    CFRelease(cf_service);
    CFRelease(cf_account);
    return status;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/99designs/keyring"
)

// SuppressKeychainUserInteraction disables macOS SecurityAgent modal prompts
// for the current process and returns a function that restores the prior
// interaction state. It is a no-op on non-macOS or non-cgo builds.
func SuppressKeychainUserInteraction() func() {
	state := C.asc_keychain_set_interaction_allowed(C.Boolean(0))
	if state.captured == 0 {
		return func() {}
	}
	if state.status != C.errSecSuccess {
		_ = C.asc_keychain_restore_interaction_allowed(state.previous)
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if state.previous != 0 {
				_ = C.asc_keychain_restore_interaction_allowed(state.previous)
			}
		})
	}
}

func probeSuppressedKeychainRead(service, keychainName, account string) int32 {
	cService := C.CString(service)
	cAccount := C.CString(account)
	var keychainPath string
	if keychainName != "" {
		keychainPath = keychainName + ".keychain"
	}
	cKeychainPath := C.CString(keychainPath)
	defer C.free(unsafe.Pointer(cService))
	defer C.free(unsafe.Pointer(cAccount))
	defer C.free(unsafe.Pointer(cKeychainPath))
	return int32(C.asc_keychain_probe_suppressed_get(cService, cAccount, cKeychainPath))
}

func allowsDarwinKeychainBackend(cfg keyring.Config) bool {
	if len(cfg.AllowedBackends) == 0 {
		return true
	}
	for _, b := range cfg.AllowedBackends {
		if b == keyring.KeychainBackend {
			return true
		}
	}
	return false
}

// wrapKeyring preserves macOS ACL/interaction failures that 99designs/keyring
// converts to ErrKeyNotFound when user interaction is suppressed.
func wrapKeyring(kr keyring.Keyring, cfg keyring.Config) keyring.Keyring {
	if kr == nil || !allowsDarwinKeychainBackend(cfg) {
		return kr
	}
	return keychainAccessGuard{
		Keyring:      kr,
		service:      cfg.ServiceName,
		keychainName: cfg.KeychainName,
		probe:        probeSuppressedKeychainRead,
	}
}

type keychainAccessGuard struct {
	keyring.Keyring
	service      string
	keychainName string
	probe        func(service, keychainName, account string) int32
}

func (g keychainAccessGuard) Get(key string) (keyring.Item, error) {
	item, err := g.Keyring.Get(key)
	if !errors.Is(err, keyring.ErrKeyNotFound) || g.probe == nil {
		return item, err
	}
	switch status := g.probe(g.service, g.keychainName, key); status {
	case -25308, -25293, -25291:
		return keyring.Item{}, fmt.Errorf("keychain interaction is not allowed (%d)", status)
	default:
		return item, err
	}
}

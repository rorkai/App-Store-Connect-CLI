package auth

import (
	"errors"
	"testing"
)

func TestSuppressKeychainUserInteractionRestoresIdempotently(t *testing.T) {
	restore := SuppressKeychainUserInteraction()
	restore()
	restore()
}

func TestWrapKeychainAccessErrorClassifiesInteractionNotAllowed(t *testing.T) {
	tests := []struct {
		name            string
		err             error
		wantInteraction bool
		wantDenied      bool
	}{
		{
			name:            "osstatus -25308",
			err:             errors.New("SecItemCopyMatching failed (-25308)"),
			wantInteraction: true,
			wantDenied:      true,
		},
		{
			name:            "interaction message",
			err:             errors.New("User interaction is not allowed."),
			wantInteraction: true,
			wantDenied:      true,
		},
		{
			name:            "osstatus -25293",
			err:             errors.New("SecItemCopyMatching failed (-25293)"),
			wantInteraction: false,
			wantDenied:      true,
		},
		{
			name:            "generic failure",
			err:             errors.New("unexpected keychain error (-99999)"),
			wantInteraction: false,
			wantDenied:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := WrapKeychainAccessError(tc.err)
			if got := errors.Is(wrapped, ErrKeychainInteractionNotAllowed); got != tc.wantInteraction {
				t.Fatalf("errors.Is(ErrKeychainInteractionNotAllowed) = %v, want %v (err=%v)", got, tc.wantInteraction, wrapped)
			}
			if got := errors.Is(wrapped, ErrKeychainAccessDenied); got != tc.wantDenied {
				t.Fatalf("errors.Is(ErrKeychainAccessDenied) = %v, want %v (err=%v)", got, tc.wantDenied, wrapped)
			}
			if !errors.Is(wrapped, tc.err) {
				t.Fatalf("wrapped error lost original cause: %v", wrapped)
			}
		})
	}
}

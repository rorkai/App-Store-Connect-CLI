package signing

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestKeychainStepErrorClassifiesSecurityFailures(t *testing.T) {
	t.Run("wrong passphrase", func(t *testing.T) {
		cmd := exec.Command("sh", "-c", "exit 51")
		exitErr := cmd.Run()
		if exitErr == nil {
			t.Fatal("expected exit error")
		}
		err := keychainStepError(
			"unlock",
			[]byte("security: SecKeychainUnlock /tmp/test.keychain-db: The user name or passphrase you entered is not correct."),
			exitErr,
			[]byte("secret"),
		)
		if !shared.IsValidationError(err) {
			t.Fatalf("expected validation error, got %v", err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--keychain-password-file" {
			t.Fatalf("diagnostic = %+v (ok=%t), want invalid_input/--keychain-password-file", diag, ok)
		}
	})

	t.Run("security tool failure", func(t *testing.T) {
		cmd := exec.Command("sh", "-c", "exit 1")
		exitErr := cmd.Run()
		if exitErr == nil {
			t.Fatal("expected exit error")
		}
		err := keychainStepError("unlock", []byte("security: SecKeychainUnlock: some failure"), exitErr, nil)
		if !shared.IsValidationError(err) {
			t.Fatalf("expected validation error, got %v", err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticDependencyFailed {
			t.Fatalf("diagnostic = %+v (ok=%t), want dependency_failed", diag, ok)
		}
	})

	t.Run("deadline exceeded stays unclassified as validation", func(t *testing.T) {
		err := keychainStepError("unlock", nil, context.DeadlineExceeded, nil)
		if shared.IsValidationError(err) {
			t.Fatalf("deadline exceeded should not become validation error: %v", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded in chain, got %v", err)
		}
	})
}

func TestReadSigningKeychainPasswordClassifiesMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-password")
	_, err := readSigningKeychainPassword(shared.DefaultDeps(), missing, "unlock")
	if err == nil {
		t.Fatal("expected error for missing password file")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticFileNotFound || diag.Parameter != "--keychain-password-file" {
		t.Fatalf("diagnostic = %+v (ok=%t), want file_not_found/--keychain-password-file", diag, ok)
	}
}

func TestResolveExistingKeychainPathClassifiesMissingKeychain(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.keychain-db")
	_, err := resolveExistingKeychainPath(shared.DefaultDeps(), missing, "unlock")
	if err == nil {
		t.Fatal("expected error for missing keychain")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticFileNotFound || diag.Parameter != "--keychain" {
		t.Fatalf("diagnostic = %+v (ok=%t), want file_not_found/--keychain", diag, ok)
	}
}

func TestClassifySigningInputErrorHandlesPreflightErrors(t *testing.T) {
	err := classifySigningInputError(
		&signingInputError{
			parameter: "--profile",
			code:      shared.DiagnosticInvalidInput,
			err:       errors.New("provisioning profile is expired"),
		},
	)
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--profile" {
		t.Fatalf("diagnostic = %+v (ok=%t), want invalid_input/--profile", diag, ok)
	}

	dir := t.TempDir()
	missingReceipt := filepath.Join(dir, "missing", "receipt.json")
	receiptErr := classifySigningInputError(signingInputReadError("--receipt", os.ErrNotExist))
	if !shared.IsValidationError(receiptErr) {
		t.Fatalf("expected validation error for missing receipt dir %s, got %v", missingReceipt, receiptErr)
	}
	rDiag, ok := shared.DiagnosticFromError(receiptErr)
	if !ok || rDiag.Code != shared.DiagnosticFileNotFound || rDiag.Parameter != "--receipt" {
		t.Fatalf("receipt diagnostic = %+v (ok=%t), want file_not_found/--receipt", rDiag, ok)
	}
}

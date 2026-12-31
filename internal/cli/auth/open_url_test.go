package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenURLStopsWithTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launcher is replaced with a shell script")
	}
	dir := t.TempDir()
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := openURL(ctx, "https://example.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("openURL() error = %v, want context.Canceled", err)
	}
}

func TestOpenURLRejectsEmpty(t *testing.T) {
	if err := openURL(context.Background(), " "); err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestOpenURLRejectsInvalid(t *testing.T) {
	if err := openURL(context.Background(), "://bad"); err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestOpenURLRejectsUnsupportedScheme(t *testing.T) {
	if err := openURL(context.Background(), "file:///tmp/test"); err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestOpenURLRejectsMalformedHostURL(t *testing.T) {
	if err := openURL(context.Background(), "http://localhost:80:80/path"); err == nil {
		t.Fatal("expected error, got nil")
	}
}

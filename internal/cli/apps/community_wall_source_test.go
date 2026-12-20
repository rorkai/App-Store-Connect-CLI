package apps

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommunityWallSourceFileIsCanonical(t *testing.T) {
	sourcePath := filepath.Join("..", "..", "..", "docs", "wall-of-apps.json")
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read wall source: %v", err)
	}

	entries, err := parseCommunityWallSourceEntries(raw, sourcePath)
	if err != nil {
		t.Fatalf("parse wall source: %v", err)
	}

	rendered, err := renderCommunityWallSourceEntries(entries)
	if err != nil {
		t.Fatalf("render wall source: %v", err)
	}

	if string(raw) != rendered {
		t.Fatalf("docs/wall-of-apps.json is not in canonical order/format")
	}
}

func TestReadCommunityWallEntriesFromURLSanitizesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad\x1b[31m\x07\U000E0001body"))
	}))
	defer srv.Close()

	_, err := readCommunityWallEntriesFromURL(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error from HTTP 400")
	}
	for _, forbidden := range []string{"\x1b", "\x07", "\U000E0001"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error left %q in %q", forbidden, err.Error())
		}
	}
}

func TestReadCommunityWallEntriesFromURLRejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("a"), maxCommunityWallResponseBytes+1))
	}))
	defer srv.Close()

	_, err := readCommunityWallEntriesFromURL(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for oversized community wall response")
	}
	if !strings.Contains(err.Error(), "limit") {
		t.Fatalf("error = %q, want size limit error", err.Error())
	}
}

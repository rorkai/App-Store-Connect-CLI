package screenshots

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCapture_MacOSProviderIsKnown(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "valid.png")
	writeMinimalPNG(t, pngPath, 390, 844)

	req := CaptureRequest{
		Provider:  ProviderMacOS,
		BundleID:  "com.example.app",
		Name:      "home",
		OutputDir: dir,
	}
	result, err := CaptureWithProvider(context.Background(), req, &fakeProvider{path: pngPath})
	if err != nil {
		t.Fatalf("unexpected error for macos provider: %v", err)
	}
	if result.Provider != ProviderMacOS {
		t.Fatalf("result.Provider = %q, want %q", result.Provider, ProviderMacOS)
	}
}

func TestCapture_RejectsStaleAXeOutput(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "xcrun"), `#!/bin/sh
echo '{"devices":{"runtime":[{"udid":"SIM-UDID-123","state":"Booted","isAvailable":true}]}}'
`)
	writeExecutable(t, filepath.Join(bin, "axe"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)
	dir := t.TempDir()
	path := filepath.Join(dir, "home.png")
	writeMinimalPNG(t, path, 10, 10)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Capture(context.Background(), CaptureRequest{
		Provider: ProviderAXe, UDID: "SIM-UDID-123", Name: "home", OutputDir: dir,
	})
	if err == nil {
		t.Fatal("expected an error when AXe produced no image")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("previous image changed after failed capture: %v", err)
	}
}

func TestCapture_UnknownProvider(t *testing.T) {
	ctx := context.Background()
	req := CaptureRequest{
		Provider:  "unknown",
		BundleID:  "com.example.app",
		UDID:      "booted",
		Name:      "home",
		OutputDir: t.TempDir(),
	}

	result, err := Capture(ctx, req)
	if err == nil {
		t.Fatalf("expected error for unknown provider, got result %+v", result)
	}
	if !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("expected 'unknown provider' in error, got %q", err.Error())
	}
}

func TestCaptureWithProvider_RejectsNameWithPathSeparators(t *testing.T) {
	ctx := context.Background()
	req := CaptureRequest{
		Provider:  ProviderAXe,
		BundleID:  "com.example.app",
		UDID:      "booted",
		Name:      "../home",
		OutputDir: t.TempDir(),
	}

	fake := &fakeProvider{path: filepath.Join(t.TempDir(), "ignored.png")}
	_, err := CaptureWithProvider(ctx, req, fake)
	if err == nil {
		t.Fatal("expected validation error for path-like screenshot name")
	}
	if !strings.Contains(err.Error(), "file name without path separators") {
		t.Fatalf("expected screenshot name validation error, got %q", err.Error())
	}
}

func TestCaptureWithProvider_RequiresOutputDirectory(t *testing.T) {
	ctx := context.Background()
	req := CaptureRequest{
		Provider:  ProviderAXe,
		BundleID:  "com.example.app",
		UDID:      "booted",
		Name:      "home",
		OutputDir: "   ",
	}

	fake := &fakeProvider{path: filepath.Join(t.TempDir(), "ignored.png")}
	_, err := CaptureWithProvider(ctx, req, fake)
	if err == nil {
		t.Fatal("expected validation error for missing output directory")
	}
	if !strings.Contains(err.Error(), "output directory is required") {
		t.Fatalf("expected output directory validation error, got %q", err.Error())
	}
}

func TestCaptureWithProvider_MissingFile(t *testing.T) {
	ctx := context.Background()
	req := CaptureRequest{
		Provider:  ProviderAXe,
		BundleID:  "com.example.app",
		Name:      "home",
		OutputDir: t.TempDir(),
	}

	fake := &fakeProvider{path: filepath.Join(t.TempDir(), "nonexistent.png")}
	result, err := CaptureWithProvider(ctx, req, fake)
	if err == nil {
		t.Fatalf("expected validation error for missing file, got result %+v", result)
	}
	if !strings.Contains(err.Error(), "captured file invalid") && !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("expected file invalid or not found error, got %q", err.Error())
	}
}

func TestCaptureWithProvider_ValidPNG(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "valid.png")
	writeMinimalPNG(t, pngPath, 100, 200)

	ctx := context.Background()
	req := CaptureRequest{
		Provider:  ProviderAXe,
		BundleID:  "com.example.app",
		UDID:      "booted",
		Name:      "valid",
		OutputDir: dir,
	}

	fake := &fakeProvider{path: pngPath}
	result, err := CaptureWithProvider(ctx, req, fake)
	if err != nil {
		t.Fatalf("expected success: %v", err)
	}
	if result.Width != 100 || result.Height != 200 {
		t.Fatalf("expected 100x200, got %dx%d", result.Width, result.Height)
	}
	if result.Provider != ProviderAXe || result.BundleID != req.BundleID {
		t.Fatalf("unexpected result fields: %+v", result)
	}
	if result.Path == "" || !strings.HasSuffix(result.Path, "valid.png") {
		t.Fatalf("unexpected path: %q", result.Path)
	}
}

type fakeProvider struct {
	path    string
	request CaptureRequest
}

func (f *fakeProvider) Capture(_ context.Context, request CaptureRequest) (string, error) {
	f.request = request
	return f.path, nil
}

func TestCaptureWithProviderPreservesLiteralOutputDirectorySpelling(t *testing.T) {
	outputDir := filepath.Join(t.TempDir(), "captured ")
	pngPath := filepath.Join(t.TempDir(), "capture.png")
	writeMinimalPNG(t, pngPath, 10, 10)
	provider := &fakeProvider{path: pngPath}
	request := CaptureRequest{Provider: ProviderAXe, Name: "home", OutputDir: outputDir}
	if _, err := CaptureWithProvider(context.Background(), request, provider); err != nil {
		t.Fatalf("CaptureWithProvider() error = %v", err)
	}
	if provider.request.OutputDir != outputDir {
		t.Fatalf("provider OutputDir = %q, want %q", provider.request.OutputDir, outputDir)
	}
}

var minimalPNGCache sync.Map

// writeMinimalPNG writes a minimal valid PNG file for dimension tests.
func writeMinimalPNG(t *testing.T, path string, width, height int) {
	t.Helper()
	key := [2]int{width, height}
	if cached, ok := minimalPNGCache.Load(key); ok {
		if err := os.WriteFile(path, cached.([]byte), 0o644); err != nil {
			t.Fatalf("write PNG file: %v", err)
		}
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	data := buf.Bytes()
	minimalPNGCache.Store(key, data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write PNG file: %v", err)
	}
}

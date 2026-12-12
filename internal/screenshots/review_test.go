package screenshots

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestReviewMatrixVariantIdentity(t *testing.T) {
	t.Parallel()
	req := ReviewRequest{RawDir: t.TempDir(), FramedDir: t.TempDir(), OutputDir: t.TempDir()}
	for _, appearance := range []string{"light", "dark"} {
		for _, content := range []string{"new", "returning"} {
			for _, dir := range []string{req.RawDir, req.FramedDir} {
				writeReviewImage(t, filepath.Join(dir, "en-US", "phone", appearance, content, "home.png"), 10, 10)
			}
		}
	}
	result, err := GenerateReview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadReviewManifest(result.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range manifest.Entries {
		if entry.RawRelative != entry.FramedRelative || seen[entry.Key] {
			t.Fatalf("wrong pairing or repeated key: %+v", entry)
		}
		seen[entry.Key] = true
	}
	if len(seen) != 4 {
		t.Fatalf("got %d keys", len(seen))
	}
	legacy := &ReviewManifest{Entries: []ReviewEntry{{Key: "home"}, {Key: "home"}}}
	if _, err := selectApprovalKeys(legacy, ReviewApproveRequest{Keys: []string{"home"}}); err == nil {
		t.Fatal("ambiguous approval accepted")
	}
}

func TestGenerateReview_WritesManifestAndHTML(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	rawDir := filepath.Join(baseDir, "raw")
	framedDir := filepath.Join(baseDir, "framed")
	outputDir := filepath.Join(baseDir, "review")

	writeReviewImage(t, filepath.Join(rawDir, "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "en", "iPhone_Air", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "en", "iPhone_Air", "details.png"), 1000, 1000)

	approvalPath := filepath.Join(outputDir, defaultReviewApprovalsName)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	if err := os.WriteFile(approvalPath, []byte(`["en|iPhone_Air|home"]`), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	result, err := GenerateReview(context.Background(), ReviewRequest{
		RawDir:    rawDir,
		FramedDir: framedDir,
		OutputDir: outputDir,
	})
	if err != nil {
		t.Fatalf("GenerateReview() error: %v", err)
	}

	if _, err := os.Stat(result.ManifestPath); err != nil {
		t.Fatalf("expected manifest at %q: %v", result.ManifestPath, err)
	}
	if _, err := os.Stat(result.HTMLPath); err != nil {
		t.Fatalf("expected HTML report at %q: %v", result.HTMLPath, err)
	}

	manifestData, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("ReadFile(manifest) error: %v", err)
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("Unmarshal(manifest) error: %v", err)
	}

	if manifest.Summary.Total != 2 {
		t.Fatalf("expected total=2, got %d", manifest.Summary.Total)
	}
	if manifest.Summary.Ready != 1 {
		t.Fatalf("expected ready=1, got %d", manifest.Summary.Ready)
	}
	if manifest.Summary.MissingRaw != 1 {
		t.Fatalf("expected missing_raw=1, got %d", manifest.Summary.MissingRaw)
	}
	if manifest.Summary.InvalidSize != 1 {
		t.Fatalf("expected invalid_size=1, got %d", manifest.Summary.InvalidSize)
	}
	if manifest.Summary.Approved != 1 {
		t.Fatalf("expected approved=1, got %d", manifest.Summary.Approved)
	}
	if manifest.Summary.PendingApproval != 1 {
		t.Fatalf("expected pending=1, got %d", manifest.Summary.PendingApproval)
	}

	home := findReviewEntryByID(t, manifest.Entries, "home")
	if home.Status != reviewStatusReady {
		t.Fatalf("home status=%q, want %q", home.Status, reviewStatusReady)
	}
	if !home.Approved {
		t.Fatal("expected home to be approved")
	}
	if !home.ValidAppStoreSize {
		t.Fatal("expected home to have valid App Store size")
	}
	if len(home.DisplayTypes) == 0 {
		t.Fatal("expected home display types to be populated")
	}

	details := findReviewEntryByID(t, manifest.Entries, "details")
	if details.Status != reviewStatusMissingAndInvalid {
		t.Fatalf("details status=%q, want %q", details.Status, reviewStatusMissingAndInvalid)
	}
	if details.Approved {
		t.Fatal("expected details approval to be pending")
	}
	if details.ValidAppStoreSize {
		t.Fatal("expected details to be invalid App Store size")
	}

	htmlData, err := os.ReadFile(result.HTMLPath)
	if err != nil {
		t.Fatalf("ReadFile(html) error: %v", err)
	}
	html := string(htmlData)
	if !strings.Contains(html, "ASC Shots Review") {
		t.Fatalf("expected report title in HTML, got: %q", html)
	}
	if !strings.Contains(html, "home") {
		t.Fatalf("expected screenshot ID in HTML, got: %q", html)
	}
}

func TestGenerateReviewPreservesExplicitWhitespaceApprovalPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces from path components")
	}
	baseDir := t.TempDir()
	framedDir := filepath.Join(baseDir, "framed")
	outputDir := filepath.Join(baseDir, "review")
	approvalPath := filepath.Join(baseDir, "approved.json ")
	writeReviewImage(t, filepath.Join(framedDir, "en", "iPhone_Air", "home.png"), 1320, 2868)
	if err := os.WriteFile(approvalPath, []byte("[]\n"), 0o600); err != nil {
		t.Fatalf("write whitespace approval file: %v", err)
	}

	result, err := GenerateReview(context.Background(), ReviewRequest{
		FramedDir:    framedDir,
		OutputDir:    outputDir,
		ApprovalPath: approvalPath,
	})
	if err != nil {
		t.Fatalf("GenerateReview() error = %v", err)
	}
	if result == nil || result.ApprovalPath != approvalPath {
		t.Fatalf("GenerateReview() result = %+v, want explicit approval path %q", result, approvalPath)
	}
}

func TestMatchingAppDisplayTypes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		width, height int
		want          string
	}{
		{name: "API alias canonicalized", width: 1260, height: 2736, want: "APP_IPHONE_67"},
		{name: "distinct canonical slots preserved", width: 3840, height: 2160, want: "APP_APPLE_TV,APP_APPLE_VISION_PRO"},
		{name: "current iPad slot portrait", width: 2048, height: 2732, want: "APP_IPAD_PRO_3GEN_129"},
		{name: "current iPad slot landscape", width: 2732, height: 2048, want: "APP_IPAD_PRO_3GEN_129"},
		{name: "current iPad slot M4", width: 2064, height: 2752, want: "APP_IPAD_PRO_3GEN_129"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := strings.Join(matchingAppDisplayTypes(tt.width, tt.height), ","); got != tt.want {
				t.Fatalf("matchingAppDisplayTypes(%d, %d) = %q, want %q", tt.width, tt.height, got, tt.want)
			}
		})
	}
}

func TestReviewRejectsTruncatedImageData(t *testing.T) {
	t.Parallel()
	req := ReviewRequest{RawDir: t.TempDir(), FramedDir: t.TempDir(), OutputDir: t.TempDir()}
	for _, dir := range []string{req.RawDir, req.FramedDir} {
		for _, base := range []string{req.RawDir, req.FramedDir} {
			writeReviewImage(t, filepath.Join(base, "home.png"), 10, 10)
		}
		if err := os.Truncate(filepath.Join(dir, "home.png"), 33); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateReview(t.Context(), req); err == nil {
			t.Errorf("accepted truncated image in %s", dir)
		}
	}
}

func TestGenerateReview_RequiresFramedDirectory(t *testing.T) {
	t.Parallel()
	_, err := GenerateReview(context.Background(), ReviewRequest{
		FramedDir: filepath.Join(t.TempDir(), "missing"),
	})
	if err == nil {
		t.Fatal("expected error for missing framed directory")
	}
	if !strings.Contains(err.Error(), "read framed directory") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGenerateReview_MatchesRawByLocaleAndDevicePath(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	rawDir := filepath.Join(baseDir, "raw")
	framedDir := filepath.Join(baseDir, "framed")
	outputDir := filepath.Join(baseDir, "review")

	writeReviewImage(t, filepath.Join(rawDir, "en", "iPhone_Air", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(rawDir, "fr", "iPhone_Air", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "en", "iPhone_Air", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "fr", "iPhone_Air", "home.png"), 1320, 2868)

	result, err := GenerateReview(context.Background(), ReviewRequest{
		RawDir:    rawDir,
		FramedDir: framedDir,
		OutputDir: outputDir,
	})
	if err != nil {
		t.Fatalf("GenerateReview() error: %v", err)
	}

	manifestData, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("ReadFile(manifest) error: %v", err)
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("Unmarshal(manifest) error: %v", err)
	}

	en := findReviewEntryByIDAndLocale(t, manifest.Entries, "home", "en")
	if en.RawRelative != filepath.ToSlash(filepath.Join("en", "iPhone_Air", "home.png")) {
		t.Fatalf("en raw path = %q", en.RawRelative)
	}
	if en.Status != reviewStatusReady {
		t.Fatalf("en status = %q, want %q", en.Status, reviewStatusReady)
	}

	fr := findReviewEntryByIDAndLocale(t, manifest.Entries, "home", "fr")
	if fr.RawRelative != filepath.ToSlash(filepath.Join("fr", "iPhone_Air", "home.png")) {
		t.Fatalf("fr raw path = %q", fr.RawRelative)
	}
	if fr.Status != reviewStatusReady {
		t.Fatalf("fr status = %q, want %q", fr.Status, reviewStatusReady)
	}
}

func TestReviewPairsGeneratedFrameSuffix(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"en-US", "en-US/phone/dark/new"} {
		req := ReviewRequest{RawDir: t.TempDir(), FramedDir: t.TempDir(), OutputDir: t.TempDir()}
		name := "home-iphone-air.png"
		writeReviewImage(t, filepath.Join(req.FramedDir, dir, name), 10, 10)
		for _, raw := range []string{"home.png", name} {
			writeReviewImage(t, filepath.Join(req.RawDir, dir, raw), 10, 10)
			result, err := GenerateReview(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := LoadReviewManifest(result.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if got := manifest.Entries[0].RawRelative; got != dir+"/"+raw {
				t.Fatalf("paired %q, want %q", got, raw)
			}
		}
	}
}

func TestGenerateReview_DoesNotFallbackRawAcrossDifferentDevice(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	rawDir := filepath.Join(baseDir, "raw")
	framedDir := filepath.Join(baseDir, "framed")
	outputDir := filepath.Join(baseDir, "review")

	writeReviewImage(t, filepath.Join(rawDir, "en", "iPhone_17_Pro", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "en", "iPhone_Air", "home.png"), 1320, 2868)

	result, err := GenerateReview(context.Background(), ReviewRequest{
		RawDir:    rawDir,
		FramedDir: framedDir,
		OutputDir: outputDir,
	})
	if err != nil {
		t.Fatalf("GenerateReview() error: %v", err)
	}

	manifestData, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("ReadFile(manifest) error: %v", err)
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("Unmarshal(manifest) error: %v", err)
	}

	entry := findReviewEntryByIDAndLocale(t, manifest.Entries, "home", "en")
	if entry.Device != "iPhone_Air" {
		t.Fatalf("entry device = %q, want %q", entry.Device, "iPhone_Air")
	}
	if entry.RawPath != "" || entry.RawRelative != "" {
		t.Fatalf("expected no raw match, got raw path %q (%q)", entry.RawPath, entry.RawRelative)
	}
	if entry.Status != reviewStatusMissingRaw {
		t.Fatalf("entry status = %q, want %q", entry.Status, reviewStatusMissingRaw)
	}
}

func TestGenerateReview_DoesNotFallbackRawWhenScreenshotIDIsAmbiguous(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	rawDir := filepath.Join(baseDir, "raw")
	framedDir := filepath.Join(baseDir, "framed")
	outputDir := filepath.Join(baseDir, "review")

	writeReviewImage(t, filepath.Join(rawDir, "devA", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(rawDir, "devB", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(rawDir, "devC", "home.png"), 1320, 2868)
	writeReviewImage(t, filepath.Join(framedDir, "home.png"), 1320, 2868)

	result, err := GenerateReview(context.Background(), ReviewRequest{
		RawDir:    rawDir,
		FramedDir: framedDir,
		OutputDir: outputDir,
	})
	if err != nil {
		t.Fatalf("GenerateReview() error: %v", err)
	}

	manifestData, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatalf("ReadFile(manifest) error: %v", err)
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatalf("Unmarshal(manifest) error: %v", err)
	}

	entry := findReviewEntryByID(t, manifest.Entries, "home")
	if entry.RawPath != "" || entry.RawRelative != "" {
		t.Fatalf("expected no raw fallback for ambiguous screenshot id, got raw path %q (%q)", entry.RawPath, entry.RawRelative)
	}
	if entry.Status != reviewStatusMissingRaw {
		t.Fatalf("entry status = %q, want %q", entry.Status, reviewStatusMissingRaw)
	}
}

func TestPathOnlyURLPath_PrefixesWindowsDrivePath(t *testing.T) {
	t.Parallel()
	got := pathOnlyURLPath("C:/Users/dev/screenshots/home.png")
	want := "/C:/Users/dev/screenshots/home.png"
	if got != want {
		t.Fatalf("pathOnlyURLPath() = %q, want %q", got, want)
	}
}

func TestPathOnlyURLPath_PreservesUnixAbsolutePath(t *testing.T) {
	t.Parallel()
	got := pathOnlyURLPath("/tmp/screenshots/home.png")
	want := "/tmp/screenshots/home.png"
	if got != want {
		t.Fatalf("pathOnlyURLPath() = %q, want %q", got, want)
	}
}

func findReviewEntryByID(t *testing.T, entries []ReviewEntry, screenshotID string) ReviewEntry {
	t.Helper()
	for _, entry := range entries {
		if entry.ScreenshotID == screenshotID {
			return entry
		}
	}
	t.Fatalf("entry not found for screenshot id %q", screenshotID)
	return ReviewEntry{}
}

func findReviewEntryByIDAndLocale(t *testing.T, entries []ReviewEntry, screenshotID, locale string) ReviewEntry {
	t.Helper()
	for _, entry := range entries {
		if entry.ScreenshotID == screenshotID && entry.Locale == locale {
			return entry
		}
	}
	t.Fatalf("entry not found for screenshot id %q locale %q", screenshotID, locale)
	return ReviewEntry{}
}

var reviewPNGCache sync.Map

func writeReviewImage(t *testing.T, path string, width, height int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) error: %v", filepath.Dir(path), err)
	}
	key := [2]int{width, height}
	if cached, ok := reviewPNGCache.Load(key); ok {
		if err := os.WriteFile(path, cached.([]byte), 0o644); err != nil {
			t.Fatalf("WriteFile(%q) error: %v", path, err)
		}
		return
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		g := uint8((y * 255) / max(height, 1))
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(width, 1)),
				G: g,
				B: 200,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode(%q) error: %v", path, err)
	}
	data := buf.Bytes()
	reviewPNGCache.Store(key, data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error: %v", path, err)
	}
}

func TestGenerateReviewRefusesSymlinkedOutputManifest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	framedDir := filepath.Join(t.TempDir(), "framed")
	writeReviewImage(t, filepath.Join(framedDir, "en", "home.png"), 10, 10)
	outputDir := filepath.Join(t.TempDir(), "review")
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(outputDir, defaultReviewManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateReview(context.Background(), ReviewRequest{
		FramedDir: framedDir,
		OutputDir: outputDir,
	}); err == nil {
		t.Fatal("expected symlinked manifest.json target to be rejected")
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "keep" {
		t.Fatalf("outside file modified or missing: content=%q err=%v", string(got), err)
	}
}

func TestRenderReviewHTMLEscapesManifestAndPaths(t *testing.T) {
	var manifest ReviewManifest
	type expectation struct {
		marker, escaped string
		count           int
	}
	expected := make(map[string]expectation)
	var populate func(reflect.Value, string)
	populate = func(value reflect.Value, field string) {
		switch value.Kind() {
		case reflect.Struct:
			for i := 0; i < value.NumField(); i++ {
				member := value.Type().Field(i)
				if member.IsExported() {
					populate(value.Field(i), field+"."+member.Name)
				}
			}
		case reflect.Slice:
			value.Set(reflect.MakeSlice(value.Type(), 1, 1))
			populate(value.Index(0), field+"[0]")
		case reflect.Array:
			if value.Len() > 0 {
				populate(value.Index(0), field+"[0]")
			}
		case reflect.Map:
			key := reflect.New(value.Type().Key()).Elem()
			item := reflect.New(value.Type().Elem()).Elem()
			populate(key, field+"[key]")
			populate(item, field+"[value]")
			value.Set(reflect.MakeMap(value.Type()))
			value.SetMapIndex(key, item)
		case reflect.Pointer:
			value.Set(reflect.New(value.Type().Elem()))
			populate(value.Elem(), field)
		case reflect.String:
			marker := "XSS_" + strings.NewReplacer("[", "_", "]", "_").Replace(field) + "_END"
			payload := `"<script>` + marker + `</script>'&+` + "\x00"
			want := expectation{marker, "&#34;&lt;script&gt;" + marker + "&lt;/script&gt;&#39;&amp;&#43;�", 1}
			switch field {
			case "ReviewManifest.ApprovalPath", "ReviewManifest.Entries[0].Key", "ReviewManifest.Entries[0].ApprovalState", "ReviewManifest.Entries[0].FramedHash":
				want.count = 0 // JSON manifest metadata.
			case "ReviewManifest.Entries[0].Status":
				want.count = 0 // Only recognized status literals are rendered.
			case "ReviewManifest.Entries[0].ScreenshotID":
				want.count = 3 // ID column and both alt attributes.
			case "ReviewManifest.Entries[0].RawPath", "ReviewManifest.Entries[0].FramedPath":
				payload = filepath.Join("shots", marker+`"<script>&+.png`)
				want.escaped = "/" + marker + `%22%3Cscript%3E&amp;&#43;.png"`
				want.count = 2 // href and src.
			}
			value.SetString(payload)
			expected[field] = want
		case reflect.Bool, reflect.Int:
			// Scalar fields cannot contain attacker-controlled text.
		default:
			t.Fatalf("add escaping coverage for %s (%s)", field, value.Type())
		}
	}
	populate(reflect.ValueOf(&manifest).Elem(), "ReviewManifest")
	got := renderReviewHTML(manifest)
	for field, want := range expected {
		if count := strings.Count(got, want.escaped); count != want.count {
			t.Errorf("%s: escaped sentinel count = %d, want %d", field, count, want.count)
		}
		if count := strings.Count(got, want.marker); count != want.count {
			t.Errorf("%s: total sentinel count = %d, want %d", field, count, want.count)
		}
	}
	if strings.Contains(got, "<script>") || strings.Contains(got, "#ZgotmplZ") {
		t.Error("review HTML contains an unescaped script tag or rejected path")
	}
}

func TestEscapeReviewURLAttr(t *testing.T) {
	for input, want := range map[string]string{
		"":                        "",
		"/shots/a%3Fb%23c.png":    "/shots/a%3Fb%23c.png",
		"/shots/a.png?query":      "#ZgotmplZ",
		"/shots/a.png#fragment":   "#ZgotmplZ",
		"/C:/shots/a&b.png":       "/C:/shots/a&amp;b.png",
		"javascript:alert(1)":     "#ZgotmplZ",
		"file:///tmp/shot.png":    "#ZgotmplZ",
		"//server/share/shot.png": "//server/share/shot.png",
		`/\example.com/a.png`:     "#ZgotmplZ",
		"/\t/example.com/a.png":   "#ZgotmplZ",
	} {
		if got := escapeReviewURLAttr(input); got != want {
			t.Errorf("escapeReviewURLAttr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestReviewRejectsMislabeledImages(t *testing.T) {
	for _, ext := range []string{".jpg", ".jpeg", ".webp"} {
		req := ReviewRequest{FramedDir: t.TempDir(), OutputDir: t.TempDir()}
		writeReviewImage(t, filepath.Join(req.FramedDir, "home"+ext), 10, 10)
		if _, err := GenerateReview(t.Context(), req); err == nil {
			t.Errorf("accepted PNG data named %s", ext)
		}
	}
}

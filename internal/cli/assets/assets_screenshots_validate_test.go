package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestValidateScreenshotAssetsSortsEntriesAndKeepsHiddenWarningsNonBlocking(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidatePNG(t, dir, "02-details.png", 1242, 2688, color.RGBA{R: 20, A: 255}, png.DefaultCompression)
	writeAssetsScreenshotValidatePNG(t, dir, "01-home.png", 1242, 2688, color.RGBA{R: 10, A: 255}, png.DefaultCompression)
	writeAssetsScreenshotValidatePNG(t, dir, ".hidden.png", 1242, 2688, color.RGBA{R: 30, A: 255}, png.DefaultCompression)

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if result.ErrorCount != 0 {
		t.Fatalf("expected 0 errors, got %d", result.ErrorCount)
	}
	if result.WarningCount != 1 {
		t.Fatalf("expected 1 warning, got %d", result.WarningCount)
	}
	if result.ReadyFiles != 3 {
		t.Fatalf("expected 3 ready files, got %d", result.ReadyFiles)
	}

	wantOrder := []string{".hidden.png", "01-home.png", "02-details.png"}
	for i, want := range wantOrder {
		if result.Files[i].FileName != want {
			t.Fatalf("expected file %q at index %d, got %q", want, i, result.Files[i].FileName)
		}
		if result.Files[i].Order != i+1 {
			t.Fatalf("expected order %d at index %d, got %d", i+1, i, result.Files[i].Order)
		}
	}

	if !hasScreenshotValidateIssueWithSeverity(result.Issues, "hidden_file", screenshotValidateSeverityWarning, ".hidden.png") {
		t.Fatalf("expected hidden-file warning, got %+v", result.Issues)
	}
}

func TestValidateScreenshotAssetsMatchesUploadOrdering(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidatePNG(t, dir, "02-details.png", 1242, 2688, color.RGBA{R: 20, A: 255}, png.DefaultCompression)
	writeAssetsScreenshotValidatePNG(t, dir, "01-home.png", 1242, 2688, color.RGBA{R: 10, A: 255}, png.DefaultCompression)
	writeAssetsScreenshotValidatePNG(t, dir, ".hidden.png", 1242, 2688, color.RGBA{R: 30, A: 255}, png.DefaultCompression)

	uploadFiles, err := collectAssetFiles(dir)
	if err != nil {
		t.Fatalf("collectAssetFiles() error: %v", err)
	}

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if len(result.Files) != len(uploadFiles) {
		t.Fatalf("expected %d files, got %d", len(uploadFiles), len(result.Files))
	}
	for i, uploadFile := range uploadFiles {
		if result.Files[i].FilePath != uploadFile {
			t.Fatalf("expected validate path %q at index %d, got %q", uploadFile, i, result.Files[i].FilePath)
		}
		if result.Files[i].FileName != filepath.Base(uploadFile) {
			t.Fatalf("expected validate file name %q at index %d, got %q", filepath.Base(uploadFile), i, result.Files[i].FileName)
		}
	}
}

func TestValidateScreenshotAssetsSkipsDotfilesAndReportsDimensionMismatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	writeAssetsTestPNGWithSize(t, dir, "03-bad.png", 100, 100)
	if err := os.WriteFile(dir+"/.DS_Store", []byte("not an image"), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if result.ErrorCount != 1 {
		t.Fatalf("expected 1 error, got %d", result.ErrorCount)
	}
	if result.WarningCount != 1 {
		t.Fatalf("expected 1 warning, got %d", result.WarningCount)
	}
	if result.ReadyFiles != 1 {
		t.Fatalf("expected 1 ready file, got %d", result.ReadyFiles)
	}

	if !hasScreenshotValidateIssueWithSeverity(result.Issues, "skipped_file", screenshotValidateSeverityWarning, ".DS_Store") {
		t.Fatalf("expected skipped-file warning, got %+v", result.Issues)
	}
	if !hasScreenshotValidateIssueWithSeverity(result.Issues, "dimension_mismatch", screenshotValidateSeverityError, "03-bad.png") {
		t.Fatalf("expected dimension mismatch error, got %+v", result.Issues)
	}
}

func TestValidateScreenshotAssetsReportsFormatExtensionMismatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidatePNG(t, dir, "01-home.png", 1242, 2688, color.RGBA{R: 10, A: 255}, png.DefaultCompression)
	writeAssetsScreenshotValidateJPEG(t, dir, "02-details.png", 1242, 2688, color.RGBA{R: 20, G: 90, B: 140, A: 255})
	writeAssetsScreenshotValidateJPEG(t, dir, "03-profile.jpg", 1242, 2688, color.RGBA{R: 200, G: 30, B: 40, A: 255})

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if result.ErrorCount != 1 {
		t.Fatalf("expected 1 error, got %d (%+v)", result.ErrorCount, result.Issues)
	}
	if result.ReadyFiles != 2 {
		t.Fatalf("expected 2 ready files, got %d", result.ReadyFiles)
	}
	if !hasScreenshotValidateIssueWithSeverity(result.Issues, "format_mismatch", screenshotValidateSeverityError, "02-details.png") {
		t.Fatalf("expected format mismatch error, got %+v", result.Issues)
	}

	for _, issue := range result.Issues {
		if issue.Code != "format_mismatch" {
			continue
		}
		for _, want := range []string{"JPEG", "02-details.jpg", "PNG"} {
			if !strings.Contains(issue.Message, want) {
				t.Fatalf("expected format mismatch message to mention %q, got %q", want, issue.Message)
			}
		}
		if strings.TrimSpace(issue.Remediation) == "" {
			t.Fatal("expected remediation for the format mismatch issue")
		}
	}

	if result.Files[1].Status != screenshotValidateSeverityError {
		t.Fatalf("expected mismatched file to be reported as an error, got %+v", result.Files[1])
	}
	if result.Files[2].Status != "ok" {
		t.Fatalf("expected JPEG named .jpg to stay ready, got %+v", result.Files[2])
	}
}

func TestValidateScreenshotAssetsRemediationOnlySuggestsCollectableRenames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidateJPEG(t, dir, "01-home.png", 1242, 2688, color.RGBA{R: 20, G: 90, B: 140, A: 255})
	writeAssetsScreenshotValidateGIF(t, dir, "02-details.png", 120, 200)

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	jpegIssue := findScreenshotValidateIssue(result.Issues, "format_mismatch", "01-home.png")
	if jpegIssue == nil {
		t.Fatalf("expected a format mismatch for the JPEG named .png, got %+v", result.Issues)
	}
	if !strings.Contains(jpegIssue.Remediation, "01-home.jpg") {
		t.Fatalf("expected the JPEG remediation to name the rename target, got %q", jpegIssue.Remediation)
	}

	gifIssue := findScreenshotValidateIssue(result.Issues, "format_mismatch", "02-details.png")
	if gifIssue == nil {
		t.Fatalf("expected a format mismatch for the GIF named .png, got %+v", result.Issues)
	}
	// A .gif rename is not collectable by screenshot uploads, so the
	// remediation must not send the operator down that path.
	if strings.Contains(gifIssue.Remediation, ".gif") {
		t.Fatalf("expected no .gif rename suggestion, got %q", gifIssue.Remediation)
	}
	if strings.Contains(strings.ToLower(gifIssue.Remediation), "rename") {
		t.Fatalf("expected the GIF remediation to drop the rename advice, got %q", gifIssue.Remediation)
	}
	if !strings.Contains(strings.ToLower(gifIssue.Remediation), "re-export") {
		t.Fatalf("expected the GIF remediation to ask for a re-export, got %q", gifIssue.Remediation)
	}
}

func TestValidateScreenshotAssetsReportsDecodedPixelDuplicatesDeterministically(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	originalPath := writeAssetsScreenshotValidatePNG(t, dir, "01-original.png", 312, 390, marker, png.BestSpeed)
	duplicatePath := writeAssetsScreenshotValidatePNG(t, dir, "02-duplicate.png", 312, 390, marker, png.BestCompression)
	writeAssetsScreenshotValidatePNG(t, dir, "03-another-duplicate.png", 312, 390, marker, png.DefaultCompression)
	writeAssetsScreenshotValidatePNG(t, dir, "04-distinct.png", 312, 390, color.RGBA{R: 11, G: 20, B: 30, A: 255}, png.DefaultCompression)

	originalBytes, err := os.ReadFile(originalPath)
	if err != nil {
		t.Fatalf("read original: %v", err)
	}
	duplicateBytes, err := os.ReadFile(duplicatePath)
	if err != nil {
		t.Fatalf("read duplicate: %v", err)
	}
	if bytes.Equal(originalBytes, duplicateBytes) {
		t.Fatal("expected differently encoded PNG files")
	}

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_WATCH_SERIES_3")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if result.ErrorCount != 2 {
		t.Fatalf("expected 2 duplicate errors, got %d (%+v)", result.ErrorCount, result.Issues)
	}
	if result.ReadyFiles != 2 {
		t.Fatalf("expected 2 ready files, got %d", result.ReadyFiles)
	}
	if len(result.Files) != 4 {
		t.Fatalf("expected 4 files, got %d", len(result.Files))
	}
	if result.Files[0].Status != "ok" || result.Files[1].Status != "error" || result.Files[2].Status != "error" || result.Files[3].Status != "ok" {
		t.Fatalf("unexpected file statuses: %+v", result.Files)
	}

	for _, fileName := range []string{"02-duplicate.png", "03-another-duplicate.png"} {
		if !hasScreenshotValidateIssueWithSeverity(result.Issues, "duplicate_content", screenshotValidateSeverityError, fileName) {
			t.Fatalf("expected duplicate-content issue for %s, got %+v", fileName, result.Issues)
		}
	}
	for _, issue := range result.Issues {
		if issue.Code == "duplicate_content" && !strings.Contains(issue.Message, `"01-original.png"`) {
			t.Fatalf("expected deterministic original in duplicate message, got %q", issue.Message)
		}
	}
}

func TestValidateScreenshotAssetsPreserves16BitSamplesWhenDetectingDuplicates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidatePNG64(t, dir, "01-first.png", 312, 390, color.NRGBA64{R: 0x1201, G: 0x3400, B: 0x5600, A: 0xffff})
	writeAssetsScreenshotValidatePNG64(t, dir, "02-second.png", 312, 390, color.NRGBA64{R: 0x1202, G: 0x3400, B: 0x5600, A: 0xffff})

	result, err := validateScreenshotAssets(newAssetsUploadTestDeps(), dir, "APP_WATCH_SERIES_3")
	if err != nil {
		t.Fatalf("validateScreenshotAssets() error: %v", err)
	}

	if result.ErrorCount != 0 {
		t.Fatalf("expected distinct 16-bit samples to pass, got %d error(s): %+v", result.ErrorCount, result.Issues)
	}
	if result.ReadyFiles != 2 {
		t.Fatalf("expected 2 ready files, got %d", result.ReadyFiles)
	}
}

func TestRenderScreenshotValidateResultSkipsRedundantAPIDisplayTypeRow(t *testing.T) {
	t.Parallel()
	result := &screenshotValidateResult{
		Path:         "/tmp/screenshots",
		DisplayType:  "APP_IPHONE_65",
		TotalFiles:   1,
		ReadyFiles:   1,
		Files:        []screenshotValidateFile{{Order: 1, FilePath: "/tmp/screenshots/01-home.png", FileName: "01-home.png", Width: 1242, Height: 2688, Status: "ok"}},
		ErrorCount:   0,
		WarningCount: 0,
	}

	d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
	if err := renderScreenshotValidateResult(d, result, false); err != nil {
		t.Fatalf("renderScreenshotValidateResult() error: %v", err)
	}
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if strings.Contains(stdout, "apiDisplayType") {
		t.Fatalf("expected redundant apiDisplayType row to be omitted, got %q", stdout)
	}
}

func TestRenderScreenshotValidateResultIncludesCanonicalAPIDisplayTypeRowWhenItDiffers(t *testing.T) {
	t.Parallel()
	result := &screenshotValidateResult{
		Path:           "/tmp/screenshots",
		DisplayType:    "APP_IPHONE_69",
		APIDisplayType: "APP_IPHONE_67",
		TotalFiles:     1,
		ReadyFiles:     1,
		Files:          []screenshotValidateFile{{Order: 1, FilePath: "/tmp/screenshots/01-home.png", FileName: "01-home.png", Width: 1290, Height: 2796, Status: "ok"}},
	}

	d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
	if err := renderScreenshotValidateResult(d, result, false); err != nil {
		t.Fatalf("renderScreenshotValidateResult() error: %v", err)
	}
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "apiDisplayType") {
		t.Fatalf("expected canonical apiDisplayType row, got %q", stdout)
	}
	if !strings.Contains(stdout, "APP_IPHONE_67") {
		t.Fatalf("expected canonical API display type in output, got %q", stdout)
	}
}

func findScreenshotValidateIssue(issues []screenshotValidateIssue, code, fileName string) *screenshotValidateIssue {
	for i := range issues {
		if issues[i].Code == code && issues[i].FileName == fileName {
			return &issues[i]
		}
	}
	return nil
}

func hasScreenshotValidateIssueWithSeverity(issues []screenshotValidateIssue, code, severity, fileName string) bool {
	for _, issue := range issues {
		if issue.Code == code && issue.Severity == severity && issue.FileName == fileName {
			return true
		}
	}
	return false
}

type validatePNGKey struct {
	width       int
	height      int
	marker      color.RGBA
	compression png.CompressionLevel
}

type validatePNG64Key struct {
	width  int
	height int
	marker color.NRGBA64
}

type validateJPEGKey struct {
	width  int
	height int
	marker color.RGBA
}

var validateImageCache sync.Map

func writeAssetsScreenshotValidatePNG(t *testing.T, dir, name string, width, height int, marker color.RGBA, compression png.CompressionLevel) string {
	t.Helper()

	path := filepath.Join(dir, name)
	key := validatePNGKey{width: width, height: height, marker: marker, compression: compression}
	if cached, ok := validateImageCache.Load(key); ok {
		if err := os.WriteFile(path, cached.([]byte), 0o644); err != nil {
			t.Fatalf("write png: %v", err)
		}
		return path
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.Opaque, image.Point{}, draw.Src)
	img.SetRGBA(0, 0, marker)

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: compression}
	if err := encoder.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	data := buf.Bytes()
	validateImageCache.Store(key, data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return path
}

func writeAssetsScreenshotValidateJPEG(t *testing.T, dir, name string, width, height int, marker color.RGBA) {
	t.Helper()

	path := filepath.Join(dir, name)
	key := validateJPEGKey{width: width, height: height, marker: marker}
	if cached, ok := validateImageCache.Load(key); ok {
		if err := os.WriteFile(path, cached.([]byte), 0o644); err != nil {
			t.Fatalf("write jpeg: %v", err)
		}
		return
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: marker}, image.Point{}, draw.Src)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	data := buf.Bytes()
	validateImageCache.Store(key, data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}
}

func writeAssetsScreenshotValidateGIF(t *testing.T, dir, name string, width, height int) {
	t.Helper()

	path := filepath.Join(dir, name)
	img := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.Black, color.White})

	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create gif: %v", err)
	}
	defer file.Close()

	if err := gif.Encode(file, img, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
}

func writeAssetsScreenshotValidatePNG64(t *testing.T, dir, name string, width, height int, marker color.NRGBA64) {
	t.Helper()

	path := filepath.Join(dir, name)
	key := validatePNG64Key{width: width, height: height, marker: marker}
	if cached, ok := validateImageCache.Load(key); ok {
		if err := os.WriteFile(path, cached.([]byte), 0o644); err != nil {
			t.Fatalf("write png: %v", err)
		}
		return
	}

	img := image.NewNRGBA64(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.Opaque, image.Point{}, draw.Src)
	img.SetNRGBA64(0, 0, marker)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	data := buf.Bytes()
	validateImageCache.Store(key, data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

func TestNormalizeScreenshotPixelRowMatchesNRGBA64ModelAcrossFormatsAndAlpha(t *testing.T) {
	fullRect := image.Rect(0, 0, 6, 4)
	subRect := image.Rect(2, 1, 5, 3)

	nrgba := image.NewNRGBA(fullRect)
	nrgba64 := image.NewNRGBA64(fullRect)
	rgba := image.NewRGBA(fullRect)
	rgba64 := image.NewRGBA64(fullRect)
	paletted := image.NewPaletted(fullRect, color.Palette{color.Transparent, color.Black, color.White})

	samples8 := []color.NRGBA{
		{R: 0, G: 0, B: 0, A: 0},
		{R: 255, G: 128, B: 64, A: 0},
		{R: 17, G: 99, B: 201, A: 1},
		{R: 120, G: 200, B: 45, A: 127},
		{R: 250, G: 30, B: 180, A: 254},
		{R: 12, G: 34, B: 56, A: 255},
	}
	samples16 := []color.NRGBA64{
		{R: 0, G: 0, B: 0, A: 0},
		{R: 65535, G: 32768, B: 1000, A: 0},
		{R: 500, G: 12345, B: 54321, A: 1},
		{R: 32000, G: 48000, B: 16000, A: 32768},
		{R: 65000, G: 1024, B: 40000, A: 65534},
		{R: 1111, G: 2222, B: 3333, A: 65535},
	}

	for y := fullRect.Min.Y; y < fullRect.Max.Y; y++ {
		for x := fullRect.Min.X; x < fullRect.Max.X; x++ {
			s8 := samples8[(x+y)%len(samples8)]
			s16 := samples16[(x+y)%len(samples16)]
			nrgba.SetNRGBA(x, y, s8)
			nrgba64.SetNRGBA64(x, y, s16)
			rgba.SetRGBA(x, y, color.RGBA(s8))
			rgba64.SetRGBA64(x, y, color.RGBA64(s16))
			paletted.SetColorIndex(x, y, uint8((x+y)%3))
		}
	}

	cases := []struct {
		name string
		img  image.Image
	}{
		{name: "NRGBA", img: nrgba},
		{name: "NRGBA-subimage", img: nrgba.SubImage(subRect)},
		{name: "NRGBA64", img: nrgba64},
		{name: "NRGBA64-subimage", img: nrgba64.SubImage(subRect)},
		{name: "RGBA", img: rgba},
		{name: "RGBA-subimage", img: rgba.SubImage(subRect)},
		{name: "RGBA64", img: rgba64},
		{name: "RGBA64-subimage", img: rgba64.SubImage(subRect)},
		{name: "Paletted-fallback", img: paletted},
	}

	referenceRow := func(dst []byte, img image.Image, y int) {
		bounds := img.Bounds()
		for offsetX := 0; offsetX < bounds.Dx(); offsetX++ {
			pixel := color.NRGBA64Model.Convert(img.At(bounds.Min.X+offsetX, y)).(color.NRGBA64)
			index := offsetX * 8
			dst[index] = byte(pixel.R >> 8)
			dst[index+1] = byte(pixel.R)
			dst[index+2] = byte(pixel.G >> 8)
			dst[index+3] = byte(pixel.G)
			dst[index+4] = byte(pixel.B >> 8)
			dst[index+5] = byte(pixel.B)
			dst[index+6] = byte(pixel.A >> 8)
			dst[index+7] = byte(pixel.A)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bounds := tc.img.Bounds()
			got := make([]byte, bounds.Dx()*8)
			want := make([]byte, bounds.Dx()*8)
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				normalizeScreenshotPixelRow(got, tc.img, y)
				referenceRow(want, tc.img, y)
				if !bytes.Equal(got, want) {
					t.Fatalf("row %d mismatch:\n got=%x\nwant=%x", y, got, want)
				}
			}
		})
	}
}

func TestScreenshotsValidateDisplayTypeAlias(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeAssetsScreenshotValidatePNG(t, dir, "01-home.png", 1242, 2688, color.RGBA{R: 10, A: 255}, png.DefaultCompression)

	d := newAssetsUploadTestDeps()
	cmd := NewAssetsScreenshotsValidateCommand(d)
	if err := cmd.ParseAndRun(t.Context(), []string{"--path", dir, "--display-type", "IPHONE_65", "--output", "json"}); err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	out := d.IO.Out.(*bytes.Buffer).String()
	if !strings.Contains(out, `"displayType":"APP_IPHONE_65"`) || !strings.Contains(out, `"readyFiles":1`) {
		t.Fatalf("stdout = %q, want displayType APP_IPHONE_65 and readyFiles 1", out)
	}
}

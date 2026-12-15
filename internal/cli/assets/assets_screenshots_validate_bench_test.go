package assets

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkCheckScreenshotFiles(b *testing.B) {
	dir := b.TempDir()
	const (
		fileCount = 10
		width     = 1284
		height    = 2778
	)
	paths := make([]string, 0, fileCount)
	for i := range fileCount {
		img := image.NewRGBA(image.Rect(0, 0, width, height))
		base := uint8(i * 20)
		for y := range height {
			for x := range width {
				off := img.PixOffset(x, y)
				img.Pix[off] = base + uint8(x)
				img.Pix[off+1] = base + uint8(y)
				img.Pix[off+2] = uint8((x + y + i*17) & 0xff)
				img.Pix[off+3] = 0xff
			}
		}
		path := filepath.Join(dir, fmt.Sprintf("%02d.png", i+1))
		f, err := os.Create(path)
		if err != nil {
			b.Fatalf("create %s: %v", path, err)
		}
		if err := png.Encode(f, opaqueRGBImage{img}); err != nil {
			_ = f.Close()
			b.Fatalf("encode %s: %v", path, err)
		}
		if err := f.Close(); err != nil {
			b.Fatalf("close %s: %v", path, err)
		}
		paths = append(paths, path)
	}

	b.ResetTimer()
	for range b.N {
		result := &screenshotValidateResult{
			Files:  make([]screenshotValidateFile, 0, len(paths)),
			Issues: make([]screenshotValidateIssue, 0),
		}
		checkScreenshotFiles(result, paths, "APP_IPHONE_65")
		if result.ErrorCount != 0 {
			b.Fatalf("unexpected errors: %+v", result.Issues)
		}
		if result.ReadyFiles != fileCount {
			b.Fatalf("ready files = %d, want %d", result.ReadyFiles, fileCount)
		}
	}
}

type opaqueRGBImage struct {
	*image.RGBA
}

func (o opaqueRGBImage) Opaque() bool { return true }

func (o opaqueRGBImage) ColorModel() color.Model { return color.RGBAModel }

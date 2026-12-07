package assets

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"testing"
)

func buildTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func insertPNGChunkBeforeIEND(data []byte, chunkType string, payload []byte) []byte {
	iendLen := 12
	if len(data) < len(pngSignature)+iendLen {
		return data
	}
	prefix := data[:len(data)-iendLen]
	iend := data[len(data)-iendLen:]

	var chunk bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	chunk.Write(lenBuf[:])
	chunk.WriteString(chunkType)
	chunk.Write(payload)

	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte(chunkType))
	_, _ = crc.Write(payload)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	chunk.Write(crcBuf[:])

	out := make([]byte, 0, len(data)+chunk.Len())
	out = append(out, prefix...)
	out = append(out, chunk.Bytes()...)
	out = append(out, iend...)
	return out
}

func FuzzStablePNGDigest(f *testing.F) {
	imgRGBA := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imgRGBA.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var rgbaBuf bytes.Buffer
	_ = png.Encode(&rgbaBuf, imgRGBA)

	pal := color.Palette{color.RGBA{R: 1, G: 2, B: 3, A: 255}, color.RGBA{R: 250, G: 200, B: 100, A: 255}}
	imgPal := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	imgPal.SetColorIndex(1, 1, 1)
	var palBuf bytes.Buffer
	_ = png.Encode(&palBuf, imgPal)

	img16 := image.NewNRGBA64(image.Rect(0, 0, 2, 2))
	img16.SetNRGBA64(0, 1, color.NRGBA64{R: 0x1234, G: 0x5678, B: 0x9abc, A: 0xffff})
	var b16 bytes.Buffer
	_ = png.Encode(&b16, img16)

	f.Add(rgbaBuf.Bytes())
	f.Add(palBuf.Bytes())
	f.Add(b16.Bytes())
	f.Add([]byte{})
	f.Add(pngSignature)

	f.Fuzz(func(t *testing.T, data []byte) {
		d1, ok1 := stablePNGDigest(data)
		d2, ok2 := stablePNGDigest(data)
		if ok1 != ok2 || d1 != d2 {
			t.Fatalf("stablePNGDigest not deterministic: (%x, %v) vs (%x, %v)", d1, ok1, d2, ok2)
		}
		if !equivalentPNGBytes(data, data) {
			t.Fatalf("equivalentPNGBytes not reflexive")
		}
	})
}

func TestEquivalentPNGBytesProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(1101, 1102))
	volatileKeys := []string{"Creation Time", "date:create", "date:modify", "date:timestamp"}

	for iter := range 30 {
		w := 2 + rng.IntN(5)
		h := 2 + rng.IntN(5)
		var base, mutatedPixel []byte

		switch iter % 3 {
		case 0:
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			for y := range h {
				for x := range w {
					img.SetRGBA(x, y, color.RGBA{
						R: uint8(rng.IntN(256)),
						G: uint8(rng.IntN(256)),
						B: uint8(rng.IntN(256)),
						A: 255,
					})
				}
			}
			base = buildTestPNG(t, img)
			c := img.RGBAAt(0, 0)
			c.R ^= 0x01
			img.SetRGBA(0, 0, c)
			mutatedPixel = buildTestPNG(t, img)
		case 1:
			img := image.NewNRGBA64(image.Rect(0, 0, w, h))
			for y := range h {
				for x := range w {
					img.SetNRGBA64(x, y, color.NRGBA64{
						R: uint16(rng.IntN(65536)),
						G: uint16(rng.IntN(65536)),
						B: uint16(rng.IntN(65536)),
						A: 0xffff,
					})
				}
			}
			base = buildTestPNG(t, img)
			c := img.NRGBA64At(0, 0)
			c.G ^= 0x0001
			img.SetNRGBA64(0, 0, c)
			mutatedPixel = buildTestPNG(t, img)
		default:
			pal := color.Palette{
				color.RGBA{R: 10, G: 20, B: 30, A: 255},
				color.RGBA{R: 200, G: 150, B: 100, A: 255},
			}
			img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
			for y := range h {
				for x := range w {
					img.SetColorIndex(x, y, uint8(rng.IntN(2)))
				}
			}
			base = buildTestPNG(t, img)
			img.SetColorIndex(0, 0, img.ColorIndexAt(0, 0)^1)
			mutatedPixel = buildTestPNG(t, img)
		}

		withTime := insertPNGChunkBeforeIEND(base, "tIME", []byte{0x07, 0xEA, 12, 7, 14, 30, 0})
		vk := volatileKeys[iter%len(volatileKeys)]
		withVolatileText := insertPNGChunkBeforeIEND(withTime, "tEXt", append([]byte(vk+"\x00"), []byte("2026-12-07T00:00:00Z")...))
		withNonVolatileText := insertPNGChunkBeforeIEND(base, "tEXt", []byte("Title\x00App Screenshot"))

		if !equivalentPNGBytes(base, withVolatileText) || !equivalentPNGBytes(withVolatileText, base) {
			t.Fatalf("iter %d volatile chunks broke PNG equivalence", iter)
		}
		if equivalentPNGBytes(base, mutatedPixel) || equivalentPNGBytes(mutatedPixel, base) {
			t.Fatalf("iter %d pixel mutation was falsely treated as equivalent", iter)
		}
		if equivalentPNGBytes(base, withNonVolatileText) {
			t.Fatalf("iter %d non-volatile tEXt chunk was falsely treated as equivalent", iter)
		}
	}
}

package assets

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
)

type screenshotPixelDigest [sha256.Size]byte

func decodedScreenshotPixelDigest(path string) (screenshotPixelDigest, error) {
	img, err := decodeScreenshotPixels(path)
	if err != nil {
		return screenshotPixelDigest{}, err
	}

	return screenshotPixelDigestFromImage(img), nil
}

func screenshotPixelDigestFromImage(img image.Image) screenshotPixelDigest {
	bounds := img.Bounds()
	hasher := sha256.New()
	var dimensions [16]byte
	binary.BigEndian.PutUint64(dimensions[0:8], uint64(bounds.Dx()))
	binary.BigEndian.PutUint64(dimensions[8:16], uint64(bounds.Dy()))
	_, _ = hasher.Write(dimensions[:])

	row := make([]byte, bounds.Dx()*8)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		normalizeScreenshotPixelRow(row, img, y)
		_, _ = hasher.Write(row)
	}

	var digest screenshotPixelDigest
	copy(digest[:], hasher.Sum(nil))
	return digest
}

func decodedScreenshotPixelsEqual(leftPath, rightPath string) (bool, error) {
	left, err := decodeScreenshotPixels(leftPath)
	if err != nil {
		return false, err
	}
	right, err := decodeScreenshotPixels(rightPath)
	if err != nil {
		return false, err
	}

	return screenshotPixelsEqual(left, right), nil
}

func screenshotPixelsEqual(left, right image.Image) bool {
	leftBounds := left.Bounds()
	rightBounds := right.Bounds()
	if leftBounds.Dx() != rightBounds.Dx() || leftBounds.Dy() != rightBounds.Dy() {
		return false
	}

	leftRow := make([]byte, leftBounds.Dx()*8)
	rightRow := make([]byte, rightBounds.Dx()*8)
	for offsetY := 0; offsetY < leftBounds.Dy(); offsetY++ {
		normalizeScreenshotPixelRow(leftRow, left, leftBounds.Min.Y+offsetY)
		normalizeScreenshotPixelRow(rightRow, right, rightBounds.Min.Y+offsetY)
		if !bytes.Equal(leftRow, rightRow) {
			return false
		}
	}
	return true
}

func decodeScreenshotPixels(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	img, _, err := image.Decode(file)
	if err != nil {
		return nil, fmt.Errorf("decode image pixels for %q: %w", path, err)
	}
	return img, nil
}

func normalizeScreenshotPixelRow(dst []byte, img image.Image, y int) {
	bounds := img.Bounds()
	width := bounds.Dx()
	switch typed := img.(type) {
	case *image.NRGBA64:
		offset := typed.PixOffset(bounds.Min.X, y)
		copy(dst[:width*8], typed.Pix[offset:offset+width*8])
		return
	case *image.NRGBA:
		row := typed.Pix[typed.PixOffset(bounds.Min.X, y):]
		for offsetX := 0; offsetX < width; offsetX++ {
			pixOffset := offsetX * 4
			a := row[pixOffset+3]
			var r16, g16, b16, a16 uint16
			switch a {
			case 0:
			case 0xff:
				r16 = uint16(row[pixOffset]) * 0x101
				g16 = uint16(row[pixOffset+1]) * 0x101
				b16 = uint16(row[pixOffset+2]) * 0x101
				a16 = 0xffff
			default:
				// Mirror color.NRGBA.RGBA() -> color.NRGBA64Model.Convert integer math.
				a32 := uint32(a) * 0x101
				r32 := (uint32(row[pixOffset]) * 0x101 * uint32(a)) / 0xff
				g32 := (uint32(row[pixOffset+1]) * 0x101 * uint32(a)) / 0xff
				b32 := (uint32(row[pixOffset+2]) * 0x101 * uint32(a)) / 0xff
				r16 = uint16((r32 * 0xffff) / a32)
				g16 = uint16((g32 * 0xffff) / a32)
				b16 = uint16((b32 * 0xffff) / a32)
				a16 = uint16(a32)
			}
			index := offsetX * 8
			binary.BigEndian.PutUint16(dst[index:index+2], r16)
			binary.BigEndian.PutUint16(dst[index+2:index+4], g16)
			binary.BigEndian.PutUint16(dst[index+4:index+6], b16)
			binary.BigEndian.PutUint16(dst[index+6:index+8], a16)
		}
		return
	case *image.RGBA:
		row := typed.Pix[typed.PixOffset(bounds.Min.X, y):]
		for offsetX := 0; offsetX < width; offsetX++ {
			pixOffset := offsetX * 4
			a := row[pixOffset+3]
			var r16, g16, b16, a16 uint16
			switch a {
			case 0:
			case 0xff:
				r16 = uint16(row[pixOffset]) * 0x101
				g16 = uint16(row[pixOffset+1]) * 0x101
				b16 = uint16(row[pixOffset+2]) * 0x101
				a16 = 0xffff
			default:
				a32 := uint32(a) * 0x101
				r16 = uint16((uint32(row[pixOffset]) * 0x101 * 0xffff) / a32)
				g16 = uint16((uint32(row[pixOffset+1]) * 0x101 * 0xffff) / a32)
				b16 = uint16((uint32(row[pixOffset+2]) * 0x101 * 0xffff) / a32)
				a16 = uint16(a32)
			}
			index := offsetX * 8
			binary.BigEndian.PutUint16(dst[index:index+2], r16)
			binary.BigEndian.PutUint16(dst[index+2:index+4], g16)
			binary.BigEndian.PutUint16(dst[index+4:index+6], b16)
			binary.BigEndian.PutUint16(dst[index+6:index+8], a16)
		}
		return
	case *image.RGBA64:
		row := typed.Pix[typed.PixOffset(bounds.Min.X, y):]
		for offsetX := 0; offsetX < width; offsetX++ {
			pixOffset := offsetX * 8
			a := uint32(row[pixOffset+6])<<8 | uint32(row[pixOffset+7])
			var r16, g16, b16, a16 uint16
			switch a {
			case 0:
			case 0xffff:
				r16 = uint16(row[pixOffset])<<8 | uint16(row[pixOffset+1])
				g16 = uint16(row[pixOffset+2])<<8 | uint16(row[pixOffset+3])
				b16 = uint16(row[pixOffset+4])<<8 | uint16(row[pixOffset+5])
				a16 = 0xffff
			default:
				r32 := uint32(row[pixOffset])<<8 | uint32(row[pixOffset+1])
				g32 := uint32(row[pixOffset+2])<<8 | uint32(row[pixOffset+3])
				b32 := uint32(row[pixOffset+4])<<8 | uint32(row[pixOffset+5])
				r16 = uint16((r32 * 0xffff) / a)
				g16 = uint16((g32 * 0xffff) / a)
				b16 = uint16((b32 * 0xffff) / a)
				a16 = uint16(a)
			}
			index := offsetX * 8
			binary.BigEndian.PutUint16(dst[index:index+2], r16)
			binary.BigEndian.PutUint16(dst[index+2:index+4], g16)
			binary.BigEndian.PutUint16(dst[index+4:index+6], b16)
			binary.BigEndian.PutUint16(dst[index+6:index+8], a16)
		}
		return
	}

	for offsetX := 0; offsetX < width; offsetX++ {
		pixel := color.NRGBA64Model.Convert(img.At(bounds.Min.X+offsetX, y)).(color.NRGBA64)
		index := offsetX * 8
		binary.BigEndian.PutUint16(dst[index:index+2], pixel.R)
		binary.BigEndian.PutUint16(dst[index+2:index+4], pixel.G)
		binary.BigEndian.PutUint16(dst[index+4:index+6], pixel.B)
		binary.BigEndian.PutUint16(dst[index+6:index+8], pixel.A)
	}
}

package imgutil

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

func TestStripMetadataAndCompress_RemovesAPP1Exif(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	raw := buf.Bytes()

	// Inject a fake APP1 (EXIF) segment right after SOI (0xFF 0xD8).
	exifMarker := []byte{0xFF, 0xE1, 0x00, 0x10, 'E', 'x', 'i', 'f', 0, 0, 'T', 'E', 'S', 'T', 'G', 'P', 'S', '1'}
	withExif := append([]byte{}, raw[:2]...)
	withExif = append(withExif, exifMarker...)
	withExif = append(withExif, raw[2:]...)

	name, ct, cleaned, err := StripMetadataAndCompress("photo.jpg", "image/jpeg", withExif)
	if err != nil {
		t.Fatalf("StripMetadataAndCompress error: %v", err)
	}
	if ct != "image/jpeg" || !strings.HasSuffix(name, ".jpg") {
		t.Fatalf("unexpected output name/ct: %s %s", name, ct)
	}
	if bytes.Contains(cleaned, []byte("TESTGPS1")) {
		t.Fatalf("EXIF payload was not stripped")
	}
}

func TestStripMetadataFromDataURL(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	raw := buf.Bytes()
	exifMarker := []byte{0xFF, 0xE1, 0x00, 0x0C, 'E', 'x', 'i', 'f', 0, 0, 'S', 'E', 'C', 'R', 'E', 'T'}
	withExif := append([]byte{}, raw[:2]...)
	withExif = append(withExif, exifMarker...)
	withExif = append(withExif, raw[2:]...)

	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(withExif)
	cleanedURL, err := StripMetadataFromDataURL(dataURL)
	if err != nil {
		t.Fatalf("StripMetadataFromDataURL error: %v", err)
	}
	if !strings.HasPrefix(cleanedURL, "data:image/jpeg;base64,") {
		t.Fatalf("unexpected prefix: %s", cleanedURL[:30])
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(cleanedURL, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatalf("decode cleaned: %v", err)
	}
	if bytes.Contains(decoded, []byte("SECRET")) {
		t.Fatalf("EXIF payload was not stripped from data URL")
	}
}

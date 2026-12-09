package imgutil

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	targetCompressedImageBytes = 4 * 1024 * 1024
	chatMaxImageBytes          = 1 * 1024 * 1024
	maxImageSidePixels         = 1920
)

// ErrInvalidImage indicates that the uploaded bytes could not be decoded as a supported raster image.
var ErrInvalidImage = errors.New("некорректное или неподдерживаемое изображение")

// ErrImageTooLarge indicates that the image exceeds the maximum allowed size even after compression.
var ErrImageTooLarge = errors.New("размер изображения превышает допустимый лимит (1 МБ)")

// StripMetadataAndCompress decodes a raster image (JPEG, PNG, WebP, GIF),
// resizes it if larger than maxImageSidePixels, and always re-encodes it
// without EXIF/XMP/IPTC/GPS or other metadata chunks.
func StripMetadataAndCompress(originalName, contentType string, body []byte) (string, string, []byte, error) {
	return StripMetadataAndCompressMaxBytes(originalName, contentType, body, targetCompressedImageBytes, maxImageSidePixels)
}

// StripMetadataAndCompressMaxBytes decodes a raster image, strips all metadata,
// and compresses it so the resulting size does not exceed maxBytes when possible.
func StripMetadataAndCompressMaxBytes(originalName, contentType string, body []byte, maxBytes int, maxSide int) (string, string, []byte, error) {
	if len(body) == 0 {
		return originalName, contentType, body, nil
	}

	decoded, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return "", "", nil, ErrInvalidImage
	}

	img := resizeImageIfNeeded(decoded, maxSide)

	if hasAlphaChannel(img) {
		var b bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&b, img); err == nil && (maxBytes <= 0 || b.Len() <= maxBytes) {
			return replaceExt(originalName, ".png"), "image/png", b.Bytes(), nil
		}
	}

	sides := []int{maxSide, 1280, 960, 720, 512}
	qualities := []int{82, 74, 65, 55, 45}
	var encoded []byte
	for _, s := range sides {
		if s > maxSide {
			continue
		}
		scaled := resizeImageIfNeeded(decoded, s)
		for _, q := range qualities {
			var b bytes.Buffer
			if err := jpeg.Encode(&b, scaled, &jpeg.Options{Quality: q}); err != nil {
				continue
			}
			encoded = b.Bytes()
			if maxBytes <= 0 || len(encoded) <= maxBytes {
				return replaceExt(originalName, ".jpg"), "image/jpeg", encoded, nil
			}
		}
	}
	if len(encoded) == 0 {
		return "", "", nil, ErrInvalidImage
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		return "", "", nil, ErrImageTooLarge
	}
	return replaceExt(originalName, ".jpg"), "image/jpeg", encoded, nil
}

// StripMetadataToBytesFromDataURL decodes a base64 data:image/... URL and returns
// metadata-stripped, compressed image bytes (max 1 MB) along with filename and content type.
func StripMetadataToBytesFromDataURL(dataURL string) (string, string, []byte, error) {
	commaIdx := strings.Index(dataURL, ",")
	if commaIdx <= 0 || !strings.HasPrefix(dataURL, "data:image/") {
		return "", "", nil, ErrInvalidImage
	}
	header := strings.ToLower(dataURL[:commaIdx])
	if !strings.Contains(header, ";base64") {
		return "", "", nil, ErrInvalidImage
	}
	rawB64 := strings.TrimSpace(dataURL[commaIdx+1:])
	raw, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return "", "", nil, ErrInvalidImage
	}
	return StripMetadataAndCompressMaxBytes("chat-image.jpg", "", raw, chatMaxImageBytes, 1280)
}

// StripMetadataFromDataURL decodes a base64 data:image/... URL, strips all metadata
// by re-encoding the image, and returns a clean data URL.
func StripMetadataFromDataURL(dataURL string) (string, error) {
	_, ct, cleanBytes, err := StripMetadataToBytesFromDataURL(dataURL)
	if err != nil {
		return "", err
	}
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(cleanBytes), nil
}

func replaceExt(name, newExt string) string {
	if name == "" {
		return "image" + newExt
	}
	ext := filepath.Ext(name)
	if ext != "" {
		return strings.TrimSuffix(name, ext) + newExt
	}
	return name + newExt
}

func hasAlphaChannel(img image.Image) bool {
	b := img.Bounds()
	stepX := maxInt((b.Dx()/48)+1, 1)
	stepY := maxInt((b.Dy()/48)+1, 1)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0xffff {
				return true
			}
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func resizeImageIfNeeded(img image.Image, maxSide int) image.Image {
	if img == nil || maxSide <= 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxSide && h <= maxSide) {
		return img
	}

	newW, newH := w, h
	if w >= h {
		newW = maxSide
		newH = int(float64(h) * (float64(maxSide) / float64(w)))
	} else {
		newH = maxSide
		newW = int(float64(w) * (float64(maxSide) / float64(h)))
	}
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	return dst
}

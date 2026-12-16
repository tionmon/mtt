package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	_ "golang.org/x/image/webp"
)

type ImageInfo struct {
	Format string // jpeg | png | webp | gif
	Width  int
	Height int
	Size   int
	SHA256 string
}

// InspectImage inspects raw bytes by binary magic header and decodes dimensions
// regardless of file extension, rejecting HTML error pages and dummy placeholders.
func InspectImage(data []byte, minLongEdge, minShortEdge int) (ImageInfo, error) {
	if len(data) < 12 {
		return ImageInfo{}, errors.New("image payload too small")
	}

	format := detectMagic(data)
	if format == "" {
		return ImageInfo{}, errors.New("invalid image magic bytes (possibly HTML error page)")
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return ImageInfo{}, fmt.Errorf("failed to decode image (%s): %w", format, err)
	}

	// Reject 1x1 dummy GIFs and tiny placeholder icons (e.g. now_printing.gif).
	if cfg.Width <= 16 || cfg.Height <= 16 {
		return ImageInfo{}, fmt.Errorf("placeholder image rejected (%dx%d)", cfg.Width, cfg.Height)
	}
	if format == "gif" && (cfg.Width < 200 || cfg.Height < 200) {
		return ImageInfo{}, fmt.Errorf("gif placeholder rejected (%dx%d)", cfg.Width, cfg.Height)
	}

	longEdge, shortEdge := cfg.Width, cfg.Height
	if shortEdge > longEdge {
		longEdge, shortEdge = shortEdge, longEdge
	}
	if minLongEdge > 0 && longEdge < minLongEdge {
		return ImageInfo{}, fmt.Errorf("image resolution too low (%dx%d < long %d)", cfg.Width, cfg.Height, minLongEdge)
	}
	if minShortEdge > 0 && shortEdge < minShortEdge {
		return ImageInfo{}, fmt.Errorf("image resolution too low (%dx%d < short %d)", cfg.Width, cfg.Height, minShortEdge)
	}

	sum := sha256.Sum256(data)
	return ImageInfo{
		Format: format,
		Width:  cfg.Width,
		Height: cfg.Height,
		Size:   len(data),
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// IsPlaceholderImageURL rejects known site placeholder URLs like DMM now_printing.
func IsPlaceholderImageURL(rawURL string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	if u == "" {
		return true
	}
	return strings.Contains(u, "now_printing") ||
		strings.Contains(u, "nowprinting") ||
		strings.Contains(u, "actor_unknow") ||
		strings.Contains(u, "dummy.gif")
}

func detectMagic(data []byte) string {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "png"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "webp"
	default:
		return ""
	}
}

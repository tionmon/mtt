package fsutil

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"path/filepath"
	"testing"
)

func TestInspectImageAndPathSecurity(t *testing.T) {
	// Reject HTML masquerading as image
	if _, err := InspectImage([]byte("<html><body>403 Forbidden</body></html>"), 640, 480); err == nil {
		t.Fatalf("expected HTML to be rejected")
	}

	// Valid JPEG 800x600
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	img.Set(10, 10, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	info, err := InspectImage(buf.Bytes(), 640, 480)
	if err != nil || info.Format != "jpeg" || info.Width != 800 || info.Height != 600 {
		t.Fatalf("InspectImage valid failed: %+v err=%v", info, err)
	}

	// Low-res rejection
	if _, err := InspectImage(buf.Bytes(), 1920, 1080); err == nil {
		t.Fatalf("expected low-res rejection")
	}

	// Allowed roots traversal protection
	root := t.TempDir()
	okPath := filepath.Join(root, "sub", "a.mp4")
	if _, err := EnsureAllowedPath(okPath, []string{root}); err != nil {
		t.Fatalf("expected allowed path: %v", err)
	}
	badPath := filepath.Join(root, "..", "escape.mp4")
	if _, err := EnsureAllowedPath(badPath, []string{root}); err == nil {
		t.Fatalf("expected traversal rejection")
	}
}

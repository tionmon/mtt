package crop

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
)

func TestCropPreviewApplyAndUploadRotate(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ms := metatube.NewMockServer("tok-crop")
	defer ms.Close()

	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.MetaTubeURL = ms.URL()
	rt.MetaTubeToken = "tok-crop"
	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	cli := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	svc := NewService(store, cli, fsutil.NewPathLocker(), filepath.Join(tmp, "tmp"), func() *config.RuntimeSettings { return rt })

	mediaDir := filepath.Join(tmp, "media", "SSIS-001")
	_ = os.MkdirAll(mediaDir, 0o755)
	item, err := store.UpsertMediaItem(&db.MediaItem{
		NumberNorm: "SSIS-001",
		Provider:   "FANZA",
		ProviderID: "ssis00001",
		VideoPath:  filepath.Join(mediaDir, "SSIS-001.mp4"),
		NFOPath:    filepath.Join(mediaDir, "SSIS-001.nfo"),
		CropPos:    -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live Preview & ApplyCrop
	updated, err := svc.ApplyCrop(context.Background(), item.ID, 0.8, 0.6667, "", nil)
	if err != nil {
		t.Fatalf("ApplyCrop failed: %v", err)
	}
	if updated.CropPos != 0.8 {
		t.Fatalf("expected CropPos=0.8, got %v", updated.CropPos)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, "poster.jpg")); err != nil {
		t.Fatalf("poster.jpg not written: %v", err)
	}

	// 2. Upload + 90-degree rotation + 2:3 crop
	img := image.NewRGBA(image.Rect(0, 0, 600, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 600; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 120, G: 90, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})

	if _, err := svc.ApplyUploadedPoster(item.ID, buf.Bytes(), 0.5, 90, true); err != nil {
		t.Fatalf("ApplyUploadedPoster rotate failed: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(mediaDir, "poster.jpg"))
	info, err := fsutil.InspectImage(raw, 200, 150)
	if err != nil {
		t.Fatalf("rotated poster invalid: %v", err)
	}
	// After 90 deg rotation (900x600) and 2:3 crop -> ~400x600
	if info.Width != 400 || info.Height != 600 {
		t.Fatalf("expected 400x600 after 90deg rotate + 2:3 crop, got %dx%d", info.Width, info.Height)
	}
}

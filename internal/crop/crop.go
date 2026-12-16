package crop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
)

type Service struct {
	store       *db.Store
	mt          *metatube.Client
	locker      *fsutil.PathLocker
	localTmpDir string
	getSettings func() *config.RuntimeSettings
	onUpdated   func(media *db.MediaItem)
}

func NewService(
	store *db.Store,
	mt *metatube.Client,
	locker *fsutil.PathLocker,
	localTmpDir string,
	getSettings func() *config.RuntimeSettings,
) *Service {
	return &Service{
		store:       store,
		mt:          mt,
		locker:      locker,
		localTmpDir: localTmpDir,
		getSettings: getSettings,
	}
}

func (s *Service) SetOnUpdatedHook(fn func(media *db.MediaItem)) {
	s.onUpdated = fn
}

type StillItem struct {
	Index    int    `json:"index"`
	Kind     string `json:"kind"` // local | remote
	Name     string `json:"name"`
	LocalURL string `json:"local_url,omitempty"`
	Remote   string `json:"remote_url,omitempty"`
	Path     string `json:"path,omitempty"`
}

// ListStills returns both downloaded local stills (extrafanart/*.jpg) and remote preview_images URLs.
func (s *Service) ListStills(media *db.MediaItem) []StillItem {
	var out []StillItem
	idx := 1

	metaDir := resolveMetaDir(media)
	extraDir := filepath.Join(metaDir, "extrafanart")
	if entries, err := os.ReadDir(extraDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
				continue
			}
			out = append(out, StillItem{
				Index:    idx,
				Kind:     "local",
				Name:     e.Name(),
				LocalURL: fmt.Sprintf("/api/v1/media/%d/still/%s", media.ID, e.Name()),
				Path:     filepath.Join(extraDir, e.Name()),
			})
			idx++
		}
	}

	// Include remote preview_images from saved metadata JSON as well (for gallery cover selection even if not all saved locally)
	if media.MetadataJSON != "" {
		var info metatube.MovieInfo
		if json.Unmarshal([]byte(media.MetadataJSON), &info) == nil {
			for i, u := range info.PreviewImages {
				if strings.TrimSpace(u) == "" || fsutil.IsPlaceholderImageURL(u) {
					continue
				}
				out = append(out, StillItem{
					Index:  idx,
					Kind:   "remote",
					Name:   fmt.Sprintf("remote-%d.jpg", i+1),
					Remote: u,
				})
				idx++
			}
		}
	}
	return out
}

// Preview generates a live poster crop preview via metatube-server (falling back to local fanart.jpg if offline).
func (s *Service) Preview(ctx context.Context, mediaID int64, pos, ratio float64, customURL, badge string) ([]byte, string, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, "", err
	}
	if ratio <= 0 {
		ratio = 0.6667 // 2:3 standard poster aspect ratio
	}
	srcURL := strings.TrimSpace(customURL)
	if srcURL == "" {
		srcURL = extractCleanCoverURL(item)
	}
	if item.Provider != "" && item.ProviderID != "" {
		opts := metatube.ImageOptions{
			URL:     srcURL,
			Pos:     pos,
			Ratio:   ratio,
			Auto:    pos < 0,
			Badge:   badge,
			Quality: 92,
		}
		if img, err := s.mt.FetchImage(ctx, "primary", item.Provider, item.ProviderID, opts); err == nil && len(img.Data) > 0 {
			return img.Data, img.ContentType, nil
		}
	}

	// Fallback: crop local fanart.jpg locally when remote source is unavailable
	if item.FanartPath != "" {
		if raw, err := os.ReadFile(item.FanartPath); err == nil {
			cropped, err := cropLocalPoster(raw, pos, ratio, 0)
			if err == nil {
				return cropped, "image/jpeg", nil
			}
		}
	}
	return nil, "", errors.New("unable to generate crop preview (remote & local fanart unavailable)")
}

// ApplyCrop renders the poster from clean original cover/still source (avoiding stacked watermarks),
// atomically overwrites poster.jpg, updates crop_pos in DB, and triggers Emby refresh hook.
func (s *Service) ApplyCrop(ctx context.Context, mediaID int64, pos, ratio float64, customURL string, withBadge *bool) (*db.MediaItem, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, err
	}
	rt := s.getSettings()
	badge := ""
	useBadge := rt.BadgeEnabled && item.SubKind != "none"
	if withBadge != nil {
		useBadge = *withBadge
	}
	if useBadge {
		badge = rt.BadgeURL
		if badge == "" {
			badge = "zimu.png"
		}
	}

	data, _, err := s.Preview(ctx, mediaID, pos, ratio, customURL, badge)
	if err != nil {
		return nil, err
	}
	if _, err := fsutil.InspectImage(data, 200, 150); err != nil {
		return nil, fmt.Errorf("cropped poster validation failed: %w", err)
	}

	metaDir := resolveMetaDir(item)
	dst := filepath.Join(metaDir, "poster.jpg")
	unlock := s.locker.Lock(dst)
	err = fsutil.AtomicWriteFile(dst, data, s.localTmpDir)
	unlock()
	if err != nil {
		return nil, err
	}

	item.PosterPath = dst
	item.CropPos = pos
	updated, err := s.store.UpsertMediaItem(item)
	if err != nil {
		return nil, err
	}
	if s.onUpdated != nil {
		s.onUpdated(updated)
	}
	return updated, nil
}

// ApplyLocalStillAsPoster sets an already-downloaded local still (extrafanart/<name>) as poster.jpg with crop/rotation.
func (s *Service) ApplyLocalStillAsPoster(mediaID int64, stillName string, pos float64, rotateDeg int) (*db.MediaItem, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, err
	}
	metaDir := resolveMetaDir(item)
	extraDir := filepath.Join(metaDir, "extrafanart")
	stillPath := filepath.Join(extraDir, filepath.Base(stillName))
	if _, err := fsutil.EnsureAllowedPath(stillPath, []string{extraDir}); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(stillPath)
	if err != nil {
		return nil, err
	}
	return s.ApplyUploadedPoster(mediaID, raw, pos, rotateDeg, true)
}

// ApplyUploadedPoster accepts clipboard-pasted or uploaded image bytes, optionally rotates (90/180/270)
// and crops to 2:3 poster aspect ratio, then atomically writes poster.jpg.
func (s *Service) ApplyUploadedPoster(mediaID int64, raw []byte, pos float64, rotateDeg int, crop23 bool) (*db.MediaItem, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, err
	}
	if _, err := fsutil.InspectImage(raw, 160, 120); err != nil {
		return nil, fmt.Errorf("invalid uploaded image: %w", err)
	}

	var outBytes []byte
	if crop23 || rotateDeg != 0 {
		ratio := 0.0
		if crop23 {
			ratio = 0.6667
		}
		outBytes, err = cropLocalPoster(raw, pos, ratio, rotateDeg)
		if err != nil {
			return nil, err
		}
	} else {
		outBytes = raw
	}

	metaDir := resolveMetaDir(item)
	dst := filepath.Join(metaDir, "poster.jpg")
	unlock := s.locker.Lock(dst)
	err = fsutil.AtomicWriteFile(dst, outBytes, s.localTmpDir)
	unlock()
	if err != nil {
		return nil, err
	}

	item.PosterPath = dst
	item.CropPos = pos
	updated, err := s.store.UpsertMediaItem(item)
	if err != nil {
		return nil, err
	}
	if s.onUpdated != nil {
		s.onUpdated(updated)
	}
	return updated, nil
}

func cropLocalPoster(raw []byte, pos, ratio float64, rotateDeg int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	img = rotateImage(img, rotateDeg)

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var result image.Image = img

	if ratio > 0 && w > 0 && h > 0 {
		targetW := int(float64(h) * ratio)
		if targetW > 0 && targetW < w {
			if pos < 0 || pos > 1 {
				pos = 0.5
			}
			x0 := b.Min.X + int(float64(w-targetW)*pos)
			if x0 < b.Min.X {
				x0 = b.Min.X
			}
			if x0+targetW > b.Max.X {
				x0 = b.Max.X - targetW
			}
			dst := image.NewRGBA(image.Rect(0, 0, targetW, h))
			draw.Draw(dst, dst.Bounds(), img, image.Pt(x0, b.Min.Y), draw.Src)
			result = dst
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, result, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func rotateImage(src image.Image, deg int) image.Image {
	deg = ((deg % 360) + 360) % 360
	if deg == 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch deg {
	case 90:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 180:
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, h-1-y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 270:
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	default:
		return src
	}
}

func resolveMetaDir(item *db.MediaItem) string {
	if item.NFOPath != "" {
		return filepath.Dir(item.NFOPath)
	}
	if item.PosterPath != "" {
		return filepath.Dir(item.PosterPath)
	}
	return filepath.Dir(item.VideoPath)
}

func extractCleanCoverURL(item *db.MediaItem) string {
	if item.MetadataJSON == "" {
		return ""
	}
	var info metatube.MovieInfo
	if json.Unmarshal([]byte(item.MetadataJSON), &info) != nil {
		return ""
	}
	for _, u := range []string{info.BigCoverURL, info.CoverURL, info.BigThumbURL, info.ThumbURL} {
		if strings.TrimSpace(u) != "" && !fsutil.IsPlaceholderImageURL(u) {
			return strings.TrimSpace(u)
		}
	}
	return ""
}

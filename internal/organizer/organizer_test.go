package organizer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/trailer"
)

func setupOrganizerEnv(t *testing.T) (*db.Store, *metatube.MockServer, *Service, *config.RuntimeSettings, string) {
	t.Helper()
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	mock := metatube.NewMockServer("tok-org")
	t.Cleanup(mock.Close)

	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-org"
	rt.PublicBaseURL = "http://mtt.local:9300"
	rt.TranslateEnabled = true
	rt.TranslateTitle = true
	rt.TranslateSummary = true

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	client := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	trSvc := trailer.NewService(client, "org-secret", filepath.Join(tmp, "tmp"), rt)
	orgSvc := NewService(store, client, trSvc, fsutil.NewPathLocker(), filepath.Join(tmp, "tmp"), func() *config.RuntimeSettings { return rt })
	return store, mock, orgSvc, rt, tmp
}

func writeDummyVideo(t *testing.T, p string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, bytes.Repeat([]byte("V"), size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOrganizeFullAssetsSeparatedMetaDirAndRetranslate(t *testing.T) {
	store, _, orgSvc, _, tmp := setupOrganizerEnv(t)

	srcDir := filepath.Join(tmp, "downloads")
	dstDir := filepath.Join(tmp, "media")
	metaDir := filepath.Join(tmp, "metadata")
	srcVideo := filepath.Join(srcDir, "[hhd800.com]@SSIS-001-1080p-C.mp4")
	writeDummyVideo(t, srcVideo, 2048)

	lib, err := store.CreateLibrary(&db.Library{
		Name:               "Main",
		SourceDir:          srcDir,
		TargetDir:          dstDir,
		MetadataDir:        metaDir,
		OrganizeMode:       "copy",
		NamingTemplate:     "{first_actor}/{number}/{number}",
		MinVideoSizeMB:     0,
		TrailerMode:        "dynamic_strm",
		WriteEmbyBackdrops: true,
		ProviderFilter:     "FANZA",
		WashPolicy:         db.DefaultWashPolicy(),
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}

	out, err := orgSvc.Organize(context.Background(), OrganizeRequest{
		Library:    lib,
		SourcePath: srcVideo,
	})
	if err != nil {
		t.Fatalf("Organize failed: %v", err)
	}

	m := out.Media
	if m.NumberNorm != "SSIS-001" {
		t.Fatalf("expected SSIS-001, got %s", m.NumberNorm)
	}
	if !strings.HasPrefix(m.Title, "[ZH] ") {
		t.Fatalf("expected translated title, got %q", m.Title)
	}
	if m.SubKind != "embedded" {
		t.Fatalf("expected sub_kind=embedded, got %q", m.SubKind)
	}
	if m.StillCount != 3 {
		t.Fatalf("expected 3 unique stills from FANZA, got %d", m.StillCount)
	}
	if !m.HasTrailer {
		t.Fatalf("expected dynamic STRM trailer created")
	}

	// Verify separated metadata dir vs video dir trailer placement!
	if !strings.HasPrefix(m.NFOPath, metaDir) {
		t.Fatalf("expected NFO inside metaDir %s, got %s", metaDir, m.NFOPath)
	}
	if !strings.HasPrefix(m.TrailerPath, dstDir) || !strings.Contains(m.TrailerPath, "trailers") {
		t.Fatalf("trailer MUST live in videoDir/trailers even when MetadataDir is set! got %s", m.TrailerPath)
	}
	// Verify Emby backdrop1..3.jpg & extrafanart/fanart1..3.jpg exist in metaDir
	mDir := filepath.Dir(m.NFOPath)
	if _, err := os.Stat(filepath.Join(mDir, "extrafanart", "fanart3.jpg")); err != nil {
		t.Fatalf("missing extrafanart/fanart3.jpg: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mDir, "backdrop1.jpg")); err != nil {
		t.Fatalf("missing Emby backdrop1.jpg: %v", err)
	}

	// Verify NFO has clean director (---- removed), clean actors (age stripped), clean title, 中文字幕 tag
	nfo, err := ReadNFO(m.NFOPath)
	if err != nil {
		t.Fatalf("ReadNFO: %v", err)
	}
	if nfo.Director != "" {
		t.Fatalf("placeholder director '----' should be cleaned, got %q", nfo.Director)
	}
	if len(nfo.Actors) == 0 || nfo.Actors[0].Name != "葵つかさ" {
		t.Fatalf("actor age suffix should be stripped, got %+v", nfo.Actors)
	}

	// Test RetranslateItem (updates NFO & DB without touching video)
	retrans, err := orgSvc.RetranslateItem(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("RetranslateItem: %v", err)
	}
	if !strings.HasPrefix(retrans.Title, "[ZH] ") {
		t.Fatalf("unexpected retranslated title: %q", retrans.Title)
	}

	// Test BackfillAssets after removing poster.jpg
	_ = os.Remove(m.PosterPath)
	if _, err := orgSvc.BackfillAssets(context.Background(), m.ID, []string{"poster"}, true); err != nil {
		t.Fatalf("BackfillAssets: %v", err)
	}
	if _, err := os.Stat(m.PosterPath); err != nil {
		t.Fatalf("BackfillAssets did not restore poster.jpg: %v", err)
	}
}

func TestCrossSourceStillsBackfillAndFC2ExtraAndModes(t *testing.T) {
	store, _, orgSvc, _, tmp := setupOrganizerEnv(t)

	// 1. Cross-source stills backfill: search without provider filter where JavBus returns 0 stills,
	// or directly test downloadStillsWithCrossSource with JavBus primary + FANZA secondary hit.
	srcDir := filepath.Join(tmp, "src2")
	dstDir := filepath.Join(tmp, "dst2")
	srcFC2 := filepath.Join(srcDir, "FC2-PPV-1234567-SP.mp4")
	writeDummyVideo(t, srcFC2, 2048)

	lib, err := store.CreateLibrary(&db.Library{
		Name:           "FC2",
		SourceDir:      srcDir,
		TargetDir:      dstDir,
		OrganizeMode:   "strm",
		NamingTemplate: "{number}/{number}",
		MinVideoSizeMB: 0,
		TrailerMode:    "off",
		WashPolicy:     db.DefaultWashPolicy(),
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err := orgSvc.Organize(context.Background(), OrganizeRequest{
		Library:    lib,
		SourcePath: srcFC2,
	})
	if err != nil {
		t.Fatalf("FC2 SP organize failed: %v", err)
	}
	if !strings.Contains(filepath.ToSlash(out.Media.VideoPath), "/extras/") {
		t.Fatalf("expected FC2 SP extra to be placed under extras/, got %s", out.Media.VideoPath)
	}
	if !strings.HasSuffix(out.Media.VideoPath, ".strm") {
		t.Fatalf("expected strm mode to produce .strm file, got %s", out.Media.VideoPath)
	}

	// 2. Empty STRM file must be rejected BEFORE scraping
	emptyStrm := filepath.Join(srcDir, "SSIS-001.strm")
	_ = os.WriteFile(emptyStrm, []byte("   \n"), 0o644)
	if _, err := orgSvc.Organize(context.Background(), OrganizeRequest{Library: lib, SourcePath: emptyStrm}); err == nil {
		t.Fatalf("expected empty .strm file to be rejected")
	}

	// 3. Cross-source still backfill explicit check (JavBus primary has 0 stills -> pulls 3 from FANZA hit)
	ctx := context.Background()
	jbInfo, err := orgSvc.mt.GetMovieInfo(ctx, "JavBus", "SSIS-001", true)
	if err != nil {
		t.Fatalf("GetMovieInfo JavBus: %v", err)
	}
	crossDir := filepath.Join(tmp, "cross-stills")
	hits := []metatube.MovieSearchResult{
		{Provider: "JavBus", ID: "SSIS-001", Number: "SSIS-001"},
		{Provider: "FANZA", ID: "ssis00001", Number: "SSIS-001"},
	}
	cnt := orgSvc.downloadStillsWithCrossSource(ctx, jbInfo, hits, crossDir, false, orgSvc.getSettings(), nil)
	if cnt != 3 {
		t.Fatalf("expected cross-source backfill to save 3 stills from FANZA, got %d", cnt)
	}
}

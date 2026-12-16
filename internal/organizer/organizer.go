package organizer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/trailer"
)

type Service struct {
	store       *db.Store
	mt          *metatube.Client
	trailers    *trailer.Service
	locker      *fsutil.PathLocker
	localTmpDir string
	getSettings func() *config.RuntimeSettings
	onLibraryOK func(targetPath string, media *db.MediaItem)
}

func NewService(
	store *db.Store,
	mt *metatube.Client,
	trailers *trailer.Service,
	locker *fsutil.PathLocker,
	localTmpDir string,
	getSettings func() *config.RuntimeSettings,
) *Service {
	return &Service{
		store:       store,
		mt:          mt,
		trailers:    trailers,
		locker:      locker,
		localTmpDir: localTmpDir,
		getSettings: getSettings,
	}
}

func (s *Service) SetOnSuccessHook(fn func(targetPath string, media *db.MediaItem)) {
	s.onLibraryOK = fn
}

type OrganizeRequest struct {
	Library       *db.Library
	SourcePath    string
	ManualNumber  string
	OverrideURL   string
	DryRun        bool
	ForceRefresh  bool
	SharedPrimary    *db.MediaItem             // Non-nil when processing CD2+ reusing CD1 master metadata & folder
	BeforePlaceVideo func(targetPath string) error // Optional hook for same-path wash archiving right before overwrite
	LogFn            func(string)
}

type OrganizePlan struct {
	SourcePath     string   `json:"source_path"`
	TargetVideo    string   `json:"target_video"`
	TargetNFO      string   `json:"target_nfo"`
	TargetMetaDir  string   `json:"target_meta_dir"`
	TargetTrailer  string   `json:"target_trailer"`
	OrganizeMode   string   `json:"organize_mode"`
	Number         string   `json:"number"`
	Provider       string   `json:"provider"`
	ProviderID     string   `json:"provider_id"`
	Title          string   `json:"title"`
	SubKind        string   `json:"sub_kind"`
	StillSources   []string `json:"still_sources"`
	WillWriteNFO   bool     `json:"will_write_nfo"`
	WillWriteArt   bool     `json:"will_write_art"`
	WillWriteTrail bool     `json:"will_write_trailer"`
	Warnings       []string `json:"warnings,omitempty"`
}

type OrganizeOutput struct {
	Media              *db.MediaItem
	Plan               *OrganizePlan
	TranslationPartial bool
}

// Organize executes the full metadata scraping, post-scrape concurrent translation,
// HD 3-piece asset placement (cover + cross-source stills + dynamic trailer), file placement,
// and atomic NFO persistence.
func (s *Service) Organize(ctx context.Context, req OrganizeRequest) (*OrganizeOutput, error) {
	logf := func(format string, args ...any) {
		if req.LogFn != nil {
			req.LogFn(fmt.Sprintf(format, args...))
		}
	}

	rt := s.getSettings()
	lib := req.Library
	if lib == nil {
		return nil, errors.New("library is required")
	}
	srcPath := fsutil.NormalizeNFC(req.SourcePath)
	st, err := os.Stat(srcPath)
	if err != nil {
		return nil, fmt.Errorf("source missing: %w", err)
	}
	if st.IsDir() {
		return nil, errors.New("source path is a directory")
	}

	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}

	// 1. Pre-check classification (reject empty STRM and junk before touching upstream APIs!)
	cls := parser.ClassifyFile(srcPath, st.Size(), lib.MinVideoSizeMB, cleanerCfg)
	if cls.Kind == "empty_strm" {
		return nil, errors.New("source STRM file is empty")
	}
	if !cls.Keep || (cls.Kind != "video" && cls.Kind != "strm") {
		return nil, fmt.Errorf("skipped non-media file (%s)", cls.Reason)
	}

	// 2. Clean filename & parse number/part/subtitle/resolution
	parsed := parser.ParsePath(srcPath, cleanerCfg)
	extSubs := findAdjacentSubtitles(srcPath)
	subKind := computeSubKind(parsed.HasChineseSub, len(extSubs) > 0)
	logf("parsed %q -> number=%s short=%s part=%d sub=%s res=%s extra=%v",
		parsed.OriginalName, parsed.Number, parsed.ShortNumber, parsed.PartIndex, subKind, parsed.Resolution, parsed.IsExtra)

	// 3. Scrape metadata (or reuse CD1 master metadata for CD2+)
	var info *metatube.MovieInfo
	var searchHits []metatube.MovieSearchResult
	var translatedTitle, translatedSummary string
	var translationFailed bool

	if req.SharedPrimary != nil && req.SharedPrimary.Provider != "" {
		logf("multipart CD%d reusing master metadata from %s:%s", parsed.PartIndex, req.SharedPrimary.Provider, req.SharedPrimary.ProviderID)
		info = &metatube.MovieInfo{
			ID:          req.SharedPrimary.ProviderID,
			Number:      req.SharedPrimary.NumberNorm,
			Title:       req.SharedPrimary.OriginalTitle,
			Summary:     req.SharedPrimary.OriginalSummary,
			Provider:    req.SharedPrimary.Provider,
			Maker:       req.SharedPrimary.Maker,
			Series:      req.SharedPrimary.Series,
			Label:       req.SharedPrimary.Label,
			Director:    req.SharedPrimary.Director,
			Actors:      req.SharedPrimary.Actors,
			Genres:      req.SharedPrimary.Genres,
			Score:       req.SharedPrimary.Score,
			Runtime:     req.SharedPrimary.Runtime,
			ReleaseDate: req.SharedPrimary.ReleaseDate,
		}
		translatedTitle = req.SharedPrimary.TranslatedTitle
		translatedSummary = req.SharedPrimary.Summary
	} else {
		hits, err := s.mt.SearchMovieWithFallback(ctx, parsed, req.ManualNumber, req.OverrideURL, lib.ProviderFilter)
		if err != nil {
			return nil, fmt.Errorf("metatube search failed: %w", err)
		}
		if strings.TrimSpace(lib.ProviderFilter) == "" && len(hits) > 1 {
			sort.SliceStable(hits, func(i, j int) bool {
				pi, pj := organizerProviderRank(hits[i].Provider), organizerProviderRank(hits[j].Provider)
				if pi != pj {
					return pi < pj
				}
				return hits[i].Score > hits[j].Score
			})
		}
		searchHits = hits
		best := hits[0]
		logf("matched %s:%s (%s) among %d hits", best.Provider, best.ID, best.Number, len(hits))

		info, err = s.mt.GetMovieInfo(ctx, best.Provider, best.ID, !req.ForceRefresh)
		if err != nil {
			return nil, fmt.Errorf("metatube movie info failed: %w", err)
		}
	}

	// 4. Sanitize metadata text
	canonicalNumber := strings.ToUpper(strings.TrimSpace(info.Number))
	if canonicalNumber == "" {
		if req.ManualNumber != "" {
			canonicalNumber = strings.ToUpper(strings.TrimSpace(req.ManualNumber))
		} else {
			canonicalNumber = parsed.Number
		}
	}
	cleanActors := parser.CleanActors(info.Actors)
	cleanDirector := parser.CleanDirector(info.Director)
	origTitle := parser.CleanTitle(info.Title, canonicalNumber, cleanActors)
	origSummary := parser.CleanSummary(info.Summary)
	cleanGenres := applyGenreSubstitutions(info.Genres, rt.GenreSubstitutions)

	// 5. Post-scrape concurrent translation (only after valid metadata is fetched, saving tokens!)
	displayTitle := origTitle
	displaySummary := origSummary
	if req.SharedPrimary != nil {
		if translatedTitle != "" {
			displayTitle = translatedTitle
		}
		if translatedSummary != "" {
			displaySummary = translatedSummary
		}
	} else if rt.TranslateEnabled && !req.DryRun {
		var wg sync.WaitGroup
		var titleErr, sumErr error
		if rt.TranslateTitle && origTitle != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tr, eng, err := s.mt.Translate(ctx, origTitle, "auto", rt.TranslateTargetLang, rt, req.ForceRefresh)
				if err != nil {
					titleErr = err
					return
				}
				translatedTitle = tr
				logf("translated title via %s", eng)
			}()
		}
		if rt.TranslateSummary && origSummary != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tr, eng, err := s.mt.Translate(ctx, origSummary, "auto", rt.TranslateTargetLang, rt, req.ForceRefresh)
				if err != nil {
					sumErr = err
					return
				}
				translatedSummary = tr
				logf("translated summary via %s", eng)
			}()
		}
		wg.Wait()
		if titleErr != nil || sumErr != nil {
			translationFailed = true
			logf("translation warning: titleErr=%v summaryErr=%v (original text preserved)", titleErr, sumErr)
		}
		if translatedTitle != "" {
			displayTitle = translatedTitle
		}
		if translatedSummary != "" {
			displaySummary = translatedSummary
		}
	}

	// 6. Compute destination paths (video dir vs optional independent metadata dir)
	firstActor := ""
	if len(cleanActors) > 0 {
		firstActor = cleanActors[0]
	}
	year := ""
	releaseDate := ""
	if len(info.ReleaseDate) >= 10 {
		releaseDate = info.ReleaseDate[:10]
		year = info.ReleaseDate[:4]
	}
	shortNum := parsed.ShortNumber
	if shortNum == "" {
		shortNum = canonicalNumber
	}

	suffix := ""
	if len(parsed.SuffixTags) > 0 {
		suffix = "-" + strings.Join(parsed.SuffixTags, "-")
	}
	tmplVars := map[string]string{
		"letter":      parser.NumberInitialLetter(canonicalNumber),
		"alpha":       parser.NumberAlphaLetter(canonicalNumber),
		"provider":    info.Provider,
		"id":          info.ID,
		"number":      canonicalNumber,
		"short_num":   shortNum,
		"title":       displayTitle,
		"series":      strings.TrimSpace(info.Series),
		"maker":       strings.TrimSpace(info.Maker),
		"label":       strings.TrimSpace(info.Label),
		"director":    cleanDirector,
		"actors":      strings.Join(cleanActors, ","),
		"first_actor": firstActor,
		"year":        year,
		"date":        releaseDate,
		"resolution":  parsed.Resolution,
		"category":    parsed.Category,
	}

	var videoDir, metaDir, fileStem string
	srcExt := filepath.Ext(srcPath)
	mode := strings.ToLower(strings.TrimSpace(lib.OrganizeMode))

	if req.SharedPrimary != nil && req.SharedPrimary.VideoPath != "" {
		// Multipart CD2+ strictly joins CD1's exact folder!
		videoDir = filepath.Dir(req.SharedPrimary.VideoPath)
		if req.SharedPrimary.NFOPath != "" {
			metaDir = filepath.Dir(req.SharedPrimary.NFOPath)
		} else {
			metaDir = videoDir
		}
		_, fileStem = parser.RenderTemplatePath(lib.NamingTemplate, tmplVars, suffix, parsed.PartIndex)
	} else if mode == "inplace" {
		videoDir = filepath.Dir(srcPath)
		metaDir = videoDir
		if lib.MetadataDir != "" {
			rel, _ := filepath.Rel(lib.SourceDir, videoDir)
			if rel != "" && !strings.HasPrefix(rel, "..") {
				metaDir = filepath.Join(lib.MetadataDir, rel)
			}
		}
		fileStem = strings.TrimSuffix(filepath.Base(srcPath), srcExt)
	} else {
		relDir, stem := parser.RenderTemplatePath(lib.NamingTemplate, tmplVars, suffix, parsed.PartIndex)
		fileStem = stem
		if parsed.IsExtra {
			// FC2 SP / gift extras automatically placed under extras/ so Emby shows them as special features.
			relDir = filepath.Join(relDir, "extras")
		}
		baseTarget := lib.TargetDir
		if baseTarget == "" {
			baseTarget = lib.SourceDir
		}
		videoDir = filepath.Join(baseTarget, relDir)
		metaDir = videoDir
		if lib.MetadataDir != "" {
			metaDir = filepath.Join(lib.MetadataDir, relDir)
		}
	}

	targetExt := srcExt
	if mode == "strm" {
		targetExt = ".strm"
	}
	targetVideo := filepath.Join(videoDir, fileStem+targetExt)
	targetNFO := filepath.Join(metaDir, fileStem+".nfo")
	// Trailer ALWAYS resides in videoDir/trailers/ (even when metadataDir is separated!) so Emby recognizes it.
	trailerExt := ".strm"
	if lib.TrailerMode == "download_mp4" {
		trailerExt = ".mp4"
	}
	targetTrailer := filepath.Join(videoDir, "trailers", fileStem+"-trailer"+trailerExt)

	plan := &OrganizePlan{
		SourcePath:     srcPath,
		TargetVideo:    targetVideo,
		TargetNFO:      targetNFO,
		TargetMetaDir:  metaDir,
		TargetTrailer:  targetTrailer,
		OrganizeMode:   mode,
		Number:         canonicalNumber,
		Provider:       info.Provider,
		ProviderID:     info.ID,
		Title:          displayTitle,
		SubKind:        subKind,
		WillWriteNFO:   true,
		WillWriteArt:   req.SharedPrimary == nil,
		WillWriteTrail: req.SharedPrimary == nil && lib.TrailerMode != "off" && !parsed.IsExtra,
	}

	if mode == "hardlink" {
		if same, err := fsutil.SameDevice(srcPath, targetVideo); err == nil && !same {
			plan.Warnings = append(plan.Warnings, "源目录与目标目录不在同一挂载设备，硬链接将失败，请检查容器卷挂载或改用 symlink/move")
		}
	}

	if req.DryRun {
		return &OrganizeOutput{Plan: plan}, nil
	}

	// 7. Execute file placement (hardlink / symlink / move / copy / inplace / strm)
	if req.BeforePlaceVideo != nil {
		if err := req.BeforePlaceVideo(targetVideo); err != nil {
			return nil, fmt.Errorf("pre-place wash archive: %w", err)
		}
	}
	if err := s.placeVideoFile(mode, srcPath, targetVideo, lib.SourceDir); err != nil {
		return nil, fmt.Errorf("place video (%s): %w", mode, err)
	}
	// Migrate adjacent external subtitles alongside video
	if mode != "inplace" && mode != "strm" && len(extSubs) > 0 {
		for _, subPath := range extSubs {
			subName := buildTargetSubName(fileStem, subPath)
			dstSub := filepath.Join(videoDir, subName)
			if !strings.EqualFold(subPath, dstSub) {
				_ = s.placeSupportFile(mode, subPath, dstSub)
			}
		}
	}

	// 8. HD 3-piece asset placement (master CD1 or single-part movies)
	var posterPath, fanartPath, thumbPath, trailerPath string
	var stillCount int
	var hasTrailer bool

	if req.SharedPrimary != nil {
		posterPath = req.SharedPrimary.PosterPath
		fanartPath = req.SharedPrimary.FanartPath
		thumbPath = req.SharedPrimary.ThumbPath
		stillCount = req.SharedPrimary.StillCount
		hasTrailer = req.SharedPrimary.HasTrailer
		trailerPath = req.SharedPrimary.TrailerPath
	} else if !parsed.IsExtra {
		badge := ""
		if rt.BadgeEnabled && subKind != "none" {
			badge = rt.BadgeURL
			if badge == "" {
				badge = "zimu.png"
			}
		}
		posterPath, fanartPath, thumbPath = s.downloadMainArtwork(ctx, info, metaDir, badge, rt, logf)
		stillCount = s.downloadStillsWithCrossSource(ctx, info, searchHits, metaDir, lib.WriteEmbyBackdrops, rt, logf)
		if lib.TrailerMode != "off" {
			tp, ok := s.writeTrailerAsset(ctx, lib.TrailerMode, canonicalNumber, info, targetTrailer, rt, logf)
			if ok {
				trailerPath = tp
				hasTrailer = true
			}
		}
	}

	// 9. Atomic NFO persistence
	nfo := buildMovieNFO(info, canonicalNumber, displayTitle, origTitle, displaySummary, origSummary,
		cleanDirector, cleanActors, cleanGenres, year, releaseDate, subKind, parsed, posterPath, fanartPath, thumbPath)
	if err := WriteNFOAtomic(s.locker, targetNFO, nfo, s.localTmpDir); err != nil {
		return nil, fmt.Errorf("write NFO: %w", err)
	}

	// 10. Persist to SQLite media_items
	metaBytes, _ := json.Marshal(info)
	score := ComputeQualityScore(parsed.Resolution, subKind, parsed.IsUncensored, st.Size(), lib.WashPolicy)
	mediaItem, err := s.store.UpsertMediaItem(&db.MediaItem{
		LibraryID:       lib.ID,
		ParsedNumber:    parsed.Number,
		ManualNumber:    req.ManualNumber,
		NumberNorm:      canonicalNumber,
		Provider:        info.Provider,
		ProviderID:      info.ID,
		Title:           displayTitle,
		OriginalTitle:   origTitle,
		TranslatedTitle: translatedTitle,
		Summary:         displaySummary,
		OriginalSummary: origSummary,
		Maker:           info.Maker,
		Series:          info.Series,
		Label:           info.Label,
		Director:        cleanDirector,
		ReleaseDate:     releaseDate,
		Runtime:         info.Runtime,
		Score:           info.Score,
		Actors:          cleanActors,
		Genres:          cleanGenres,
		VideoPath:       targetVideo,
		NFOPath:         targetNFO,
		PosterPath:      posterPath,
		FanartPath:      fanartPath,
		ThumbPath:       thumbPath,
		TrailerPath:     trailerPath,
		PartIndex:       parsed.PartIndex,
		Resolution:      parsed.Resolution,
		SubKind:         subKind,
		IsUncensored:    parsed.IsUncensored,
		FileSize:        st.Size(),
		StillCount:      stillCount,
		HasTrailer:      hasTrailer,
		CropPos:         -1,
		QualityScore:    score,
		MetadataJSON:    string(metaBytes),
	})
	if err != nil {
		return nil, fmt.Errorf("save media item: %w", err)
	}

	if s.onLibraryOK != nil {
		s.onLibraryOK(targetVideo, mediaItem)
	}

	return &OrganizeOutput{
		Media:              mediaItem,
		Plan:               plan,
		TranslationPartial: translationFailed,
	}, nil
}

// RetranslateItem re-translates ONLY title/summary from original text and updates NFO & DB
// without touching video, directory, artwork, or subtitles.
func (s *Service) RetranslateItem(ctx context.Context, mediaID int64) (*db.MediaItem, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, err
	}
	rt := s.getSettings()

	origTitle := item.OriginalTitle
	if origTitle == "" {
		origTitle = item.Title
	}
	origSummary := item.OriginalSummary
	if origSummary == "" {
		origSummary = item.Summary
	}

	var newTitle, newSummary string
	if rt.TranslateTitle && origTitle != "" {
		tr, _, err := s.mt.Translate(ctx, origTitle, "auto", rt.TranslateTargetLang, rt, true)
		if err != nil {
			return nil, fmt.Errorf("retranslate title failed: %w", err)
		}
		newTitle = tr
	}
	if rt.TranslateSummary && origSummary != "" {
		tr, _, err := s.mt.Translate(ctx, origSummary, "auto", rt.TranslateTargetLang, rt, true)
		if err != nil {
			return nil, fmt.Errorf("retranslate summary failed: %w", err)
		}
		newSummary = tr
	}

	if newTitle != "" {
		item.TranslatedTitle = newTitle
		item.Title = newTitle
	}
	if newSummary != "" {
		item.Summary = newSummary
	}

	if item.NFOPath != "" {
		nfo, err := ReadNFO(item.NFOPath)
		if err == nil {
			if newTitle != "" {
				nfo.Title = item.NumberNorm + " " + newTitle
			}
			if newSummary != "" {
				nfo.Plot = newSummary
				nfo.Outline = newSummary
			}
			if err := WriteNFOAtomic(s.locker, item.NFOPath, nfo, s.localTmpDir); err != nil {
				return nil, err
			}
		}
	}
	return s.store.UpsertMediaItem(item)
}

// BackfillAssets selectively downloads missing or requested poster/fanart/stills/trailer
// for an existing media item without moving the video file.
func (s *Service) BackfillAssets(ctx context.Context, mediaID int64, targets []string, force bool) (*db.MediaItem, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return nil, err
	}
	if item.Provider == "" || item.ProviderID == "" {
		return nil, errors.New("media item has no MetaTube provider/id")
	}
	rt := s.getSettings()
	info, err := s.mt.GetMovieInfo(ctx, item.Provider, item.ProviderID, !force)
	if err != nil {
		return nil, err
	}
	metaDir := filepath.Dir(item.NFOPath)
	if metaDir == "" || metaDir == "." {
		metaDir = filepath.Dir(item.VideoPath)
	}
	videoDir := filepath.Dir(item.VideoPath)

	want := make(map[string]bool)
	if len(targets) == 0 {
		want["poster"], want["fanart"], want["stills"], want["trailer"] = true, true, true, true
	} else {
		for _, t := range targets {
			want[strings.ToLower(strings.TrimSpace(t))] = true
		}
	}

	if want["poster"] || want["fanart"] || want["thumb"] {
		badge := ""
		if rt.BadgeEnabled && item.SubKind != "none" {
			badge = rt.BadgeURL
			if badge == "" {
				badge = "zimu.png"
			}
		}
		p, f, th := s.downloadMainArtwork(ctx, info, metaDir, badge, rt, nil)
		if p != "" {
			item.PosterPath = p
		}
		if f != "" {
			item.FanartPath = f
		}
		if th != "" {
			item.ThumbPath = th
		}
	}
	if want["stills"] {
		parsed := parser.ParsePath(item.NumberNorm+".mp4", parser.DefaultCleanerConfig())
		hits, _ := s.mt.SearchMovieWithFallback(ctx, parsed, item.NumberNorm, "", "")
		writeBackdrops := true
		if lib, err := s.store.GetLibrary(item.LibraryID); err == nil {
			writeBackdrops = lib.WriteEmbyBackdrops
		}
		if cnt := s.downloadStillsWithCrossSource(ctx, info, hits, metaDir, writeBackdrops, rt, nil); cnt > 0 {
			item.StillCount = cnt
		}
	}
	if want["trailer"] {
		mode := "dynamic_strm"
		if lib, err := s.store.GetLibrary(item.LibraryID); err == nil && lib.TrailerMode != "" && lib.TrailerMode != "off" {
			mode = lib.TrailerMode
		}
		ext := ".strm"
		if mode == "download_mp4" {
			ext = ".mp4"
		}
		stem := strings.TrimSuffix(filepath.Base(item.VideoPath), filepath.Ext(item.VideoPath))
		dst := filepath.Join(videoDir, "trailers", stem+"-trailer"+ext)
		if tp, ok := s.writeTrailerAsset(ctx, mode, item.NumberNorm, info, dst, rt, nil); ok {
			item.TrailerPath = tp
			item.HasTrailer = true
		}
	}
	return s.store.UpsertMediaItem(item)
}

func (s *Service) downloadMainArtwork(
	ctx context.Context,
	info *metatube.MovieInfo,
	metaDir string,
	badge string,
	rt *config.RuntimeSettings,
	logf func(string, ...any),
) (posterPath, fanartPath, thumbPath string) {
	hdURL := info.BigCoverURL
	if hdURL == "" || fsutil.IsPlaceholderImageURL(hdURL) {
		hdURL = info.CoverURL
	}
	if hdURL == "" || fsutil.IsPlaceholderImageURL(hdURL) {
		hdURL = info.BigThumbURL
	}

	// Poster (2:3 face-detected crop via metatube-server)
	posterOpts := metatube.ImageOptions{
		URL:     hdURL,
		Pos:     -1,
		Auto:    hdURL != "",
		Badge:   badge,
		Quality: 92,
	}
	if img, err := s.mt.FetchImage(ctx, "primary", info.Provider, info.ID, posterOpts); err == nil {
		if _, err := fsutil.InspectImage(img.Data, minInt(rt.ImageMinLongEdge, 320), minInt(rt.ImageMinShortEdge, 240)); err == nil {
			dst := filepath.Join(metaDir, "poster.jpg")
			unlock := s.locker.Lock(dst)
			err = fsutil.AtomicWriteFile(dst, img.Data, s.localTmpDir)
			unlock()
			if err == nil {
				posterPath = dst
			}
		} else if logf != nil {
			logf("poster validation warning: %v", err)
		}
	}

	// Fanart (uncropped HD backdrop)
	fanartOpts := metatube.ImageOptions{URL: hdURL, Quality: 95}
	if img, err := s.mt.FetchImage(ctx, "backdrop", info.Provider, info.ID, fanartOpts); err == nil {
		if _, err := fsutil.InspectImage(img.Data, minInt(rt.ImageMinLongEdge, 320), minInt(rt.ImageMinShortEdge, 180)); err == nil {
			dst := filepath.Join(metaDir, "fanart.jpg")
			unlock := s.locker.Lock(dst)
			err = fsutil.AtomicWriteFile(dst, img.Data, s.localTmpDir)
			unlock()
			if err == nil {
				fanartPath = dst
			}
		}
	}

	// Thumb (16:9)
	thumbOpts := metatube.ImageOptions{URL: hdURL, Pos: -1, Auto: hdURL != "", Badge: badge, Quality: 90}
	if img, err := s.mt.FetchImage(ctx, "thumb", info.Provider, info.ID, thumbOpts); err == nil {
		if _, err := fsutil.InspectImage(img.Data, 320, 180); err == nil {
			dst := filepath.Join(metaDir, "thumb.jpg")
			unlock := s.locker.Lock(dst)
			err = fsutil.AtomicWriteFile(dst, img.Data, s.localTmpDir)
			unlock()
			if err == nil {
				thumbPath = dst
			}
		}
	}
	return posterPath, fanartPath, thumbPath
}

func (s *Service) downloadStillsWithCrossSource(
	ctx context.Context,
	primary *metatube.MovieInfo,
	hits []metatube.MovieSearchResult,
	metaDir string,
	writeEmbyBackdrops bool,
	rt *config.RuntimeSettings,
	logf func(string, ...any),
) int {
	maxStills := rt.MaxStillsCount
	if maxStills <= 0 {
		maxStills = 15
	}
	hc := config.NewHTTPClient(rt.ProxyURL, 25*time.Second)

	tryURLs := func(urls []string, referer string, existingHashes map[string]bool, startIdx int) int {
		need := maxStills - startIdx
		if need <= 0 {
			return 0
		}
		var cands []string
		for _, rawURL := range urls {
			if len(cands) >= need+4 {
				break
			}
			if !fsutil.IsPlaceholderImageURL(rawURL) {
				cands = append(cands, rawURL)
			}
		}
		if len(cands) == 0 {
			return 0
		}

		type fetched struct {
			data []byte
			sha  string
		}
		fetchedList := make([]*fetched, len(cands))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, u := range cands {
			wg.Add(1)
			go func(idx int, rawURL string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				data, err := fetchRawURL(ctx, hc, rawURL, referer)
				if err != nil {
					return
				}
				meta, err := fsutil.InspectImage(data, 320, 180)
				if err != nil {
					return
				}
				fetchedList[idx] = &fetched{data: data, sha: meta.SHA256}
			}(i, u)
		}
		wg.Wait()

		saved := 0
		extraDir := filepath.Join(metaDir, "extrafanart")
		for _, f := range fetchedList {
			if startIdx+saved >= maxStills {
				break
			}
			if f == nil || existingHashes[f.sha] {
				continue
			}
			existingHashes[f.sha] = true
			idx := startIdx + saved + 1
			dst := filepath.Join(extraDir, fmt.Sprintf("fanart%d.jpg", idx))
			unlock := s.locker.Lock(dst)
			writeErr := fsutil.AtomicWriteFile(dst, f.data, s.localTmpDir)
			unlock()
			if writeErr != nil {
				continue
			}
			if writeEmbyBackdrops {
				bd := filepath.Join(metaDir, fmt.Sprintf("backdrop%d.jpg", idx))
				u2 := s.locker.Lock(bd)
				_ = fsutil.AtomicWriteFile(bd, f.data, s.localTmpDir)
				u2()
			}
			saved++
		}
		return saved
	}

	seenHashes := make(map[string]bool)
	total := tryURLs(primary.PreviewImages, primary.Homepage, seenHashes, 0)
	if logf != nil {
		logf("stills from primary %s: %d saved (of %d URLs)", primary.Provider, total, len(primary.PreviewImages))
	}

	// Cross-source still backfill when primary has 0 valid stills!
	if total == 0 && len(hits) > 1 {
		for _, h := range hits {
			if strings.EqualFold(h.Provider, primary.Provider) && h.ID == primary.ID {
				continue
			}
			alt, err := s.mt.GetMovieInfo(ctx, h.Provider, h.ID, true)
			if err != nil || len(alt.PreviewImages) == 0 {
				continue
			}
			n := tryURLs(alt.PreviewImages, alt.Homepage, seenHashes, total)
			total += n
			if logf != nil && n > 0 {
				logf("cross-source stills backfill from %s: +%d saved", alt.Provider, n)
			}
			if total >= maxStills || total >= 3 {
				break
			}
		}
	}
	return total
}

func (s *Service) writeTrailerAsset(
	ctx context.Context,
	mode string,
	number string,
	info *metatube.MovieInfo,
	dstPath string,
	rt *config.RuntimeSettings,
	logf func(string, ...any),
) (string, bool) {
	switch mode {
	case "dynamic_strm":
		// Verify at least one trailer candidate exists (primary or fallback) before writing .strm
		cands, err := s.trailers.Resolve(ctx, number, info.Provider, info.ID, nil)
		if err != nil || len(cands) == 0 {
			if logf != nil {
				logf("trailer unavailable for %s: %v", number, err)
			}
			return "", false
		}
		streamURL := s.trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, number, cands[0].Provider, cands[0].ID)
		unlock := s.locker.Lock(dstPath)
		err = fsutil.AtomicWriteFile(dstPath, []byte(streamURL+"\n"), s.localTmpDir)
		unlock()
		if err != nil {
			return "", false
		}
		if logf != nil {
			logf("wrote dynamic trailer STRM (%s, %s) -> %s", cands[0].Provider, cands[0].Quality, dstPath)
		}
		return dstPath, true

	case "static_strm":
		u := strings.TrimSpace(info.PreviewVideoURL)
		if u == "" {
			u = strings.TrimSpace(info.PreviewVideoHLSURL)
		}
		if u == "" {
			cands, err := s.trailers.Resolve(ctx, number, info.Provider, info.ID, nil)
			if err == nil && len(cands) > 0 {
				u = cands[0].URL
			}
		}
		if u == "" {
			return "", false
		}
		unlock := s.locker.Lock(dstPath)
		err := fsutil.AtomicWriteFile(dstPath, []byte(u+"\n"), s.localTmpDir)
		unlock()
		return dstPath, err == nil

	case "download_mp4":
		cand, err := s.trailers.DownloadToFile(ctx, number, info.Provider, info.ID, dstPath)
		if err != nil {
			if logf != nil {
				logf("trailer download failed: %v", err)
			}
			return "", false
		}
		if logf != nil {
			logf("downloaded trailer MP4 from %s (%s)", cand.Provider, cand.Quality)
		}
		return dstPath, true
	}
	return "", false
}

func (s *Service) placeVideoFile(mode, src, dst, stopRoot string) error {
	if mode == "inplace" || strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		return nil
	}
	unlock := s.locker.Lock(dst)
	defer unlock()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	switch mode {
	case "hardlink":
		_ = os.Remove(dst)
		return os.Link(src, dst)
	case "symlink":
		_ = os.Remove(dst)
		return os.Symlink(src, dst)
	case "copy":
		return fsutil.CopyFile(src, dst)
	case "move":
		if err := fsutil.MoveFile(src, dst); err != nil {
			return err
		}
		fsutil.SafeRemoveEmptyParents(filepath.Dir(src), stopRoot)
		return nil
	case "strm":
		// If source is already a .strm, copy its URL line; otherwise write source path into .strm
		if strings.EqualFold(filepath.Ext(src), ".strm") {
			raw, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			return fsutil.AtomicWriteFile(dst, raw, s.localTmpDir)
		}
		return fsutil.AtomicWriteFile(dst, []byte(src+"\n"), s.localTmpDir)
	default:
		return fmt.Errorf("unsupported organize mode: %s", mode)
	}
}

func (s *Service) placeSupportFile(mode, src, dst string) error {
	unlock := s.locker.Lock(dst)
	defer unlock()
	switch mode {
	case "hardlink":
		_ = os.Remove(dst)
		if err := os.Link(src, dst); err == nil {
			return nil
		}
		return fsutil.CopyFile(src, dst)
	case "symlink":
		_ = os.Remove(dst)
		return os.Symlink(src, dst)
	case "move":
		return fsutil.MoveFile(src, dst)
	default:
		return fsutil.CopyFile(src, dst)
	}
}

func buildMovieNFO(
	info *metatube.MovieInfo,
	number, title, origTitle, summary, origSummary, director string,
	actors, genres []string,
	year, releaseDate, subKind string,
	parsed parser.ParseResult,
	posterPath, fanartPath, thumbPath string,
) *MovieNFO {
	nfoTitle := strings.TrimSpace(number + " " + title)
	nfoOrigTitle := strings.TrimSpace(number + " " + origTitle)

	tags := append([]string{}, genres...)
	if subKind != "none" {
		tags = append(tags, "中文字幕")
	}
	if parsed.IsUncensored {
		tags = append(tags, "无码")
	}
	if parsed.IsLTX {
		tags = append(tags, "LTX")
	}
	if parsed.Resolution != "" {
		tags = append(tags, parsed.Resolution)
	}

	nfoActors := make([]NFOActor, 0, len(actors))
	for _, a := range actors {
		nfoActors = append(nfoActors, NFOActor{Name: a, Type: "Actor"})
	}

	var set *MovieSet
	if strings.TrimSpace(info.Series) != "" {
		set = &MovieSet{Name: strings.TrimSpace(info.Series)}
	}

	nfo := &MovieNFO{
		Title:         nfoTitle,
		OriginalTitle: nfoOrigTitle,
		SortTitle:     number,
		Plot:          summary,
		OriginalPlot:  origSummary,
		Outline:       summary,
		Runtime:       info.Runtime,
		Rating:        info.Score,
		Year:          year,
		Premiered:     releaseDate,
		ReleaseDate:   releaseDate,
		Num:           number,
		ID:            number,
		UniqueIDs: []UniqueID{
			{Type: "metatube", Default: true, Value: info.Provider + ":" + info.ID},
		},
		Studio:   info.Maker,
		Maker:    info.Maker,
		Label:    info.Label,
		Director: director,
		Set:      set,
		Actors:   nfoActors,
		Genres:   genres,
		Tags:     tags,
	}
	if posterPath != "" {
		nfo.Poster = filepath.Base(posterPath)
	}
	if fanartPath != "" {
		nfo.Fanart = filepath.Base(fanartPath)
	}
	if thumbPath != "" {
		nfo.Thumb = filepath.Base(thumbPath)
	}
	return nfo
}

// ComputeQualityScore scores a media file for wash/upgrade comparisons,
// distinguishing embedded vs external Chinese subtitles.
func ComputeQualityScore(resolution, subKind string, uncensored bool, fileSize int64, p db.WashPolicy) int {
	score := 0
	if uncensored {
		score += p.WeightUncensored
	}
	switch subKind {
	case "both", "embedded":
		score += p.WeightEmbeddedSub
	case "external":
		score += p.WeightExternalSub
	}
	switch strings.ToUpper(resolution) {
	case "8K":
		score += p.Weight4K + 40
	case "4K", "2160P":
		score += p.Weight4K
	case "1440P", "1080P":
		score += p.Weight1080P
	case "720P":
		score += p.Weight720P
	}
	// Small tie-breaker based on file size (capped at 40 pts for >= 20GB)
	gb := int(fileSize / (512 * 1024 * 1024))
	if gb > 40 {
		gb = 40
	}
	if gb > 0 {
		score += gb
	}
	return score
}

func findAdjacentSubtitles(videoPath string) []string {
	dir := filepath.Dir(videoPath)
	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(e.Name()), "."))
		if ext != "srt" && ext != "ass" && ext != "ssa" && ext != "vtt" {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasPrefix(lower, stem+".") || strings.HasPrefix(lower, stem+"-") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func buildTargetSubName(targetStem, srcSubPath string) string {
	ext := strings.ToLower(filepath.Ext(srcSubPath))
	lower := strings.ToLower(filepath.Base(srcSubPath))
	for _, lang := range []string{".zh-cn", ".zh-tw", ".chs", ".cht", ".chi", ".zh"} {
		if strings.Contains(lower, lang+".") {
			return targetStem + lang + ext
		}
	}
	return targetStem + ".zh-cn" + ext
}

func computeSubKind(embedded, external bool) string {
	switch {
	case embedded && external:
		return "both"
	case embedded:
		return "embedded"
	case external:
		return "external"
	default:
		return "none"
	}
}

func applyGenreSubstitutions(genres []string, subs map[string]string) []string {
	if len(subs) == 0 {
		return genres
	}
	var out []string
	for _, g := range genres {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if rep, ok := subs[g]; ok {
			if strings.TrimSpace(rep) != "" {
				out = append(out, strings.TrimSpace(rep))
			}
			continue
		}
		out = append(out, g)
	}
	return out
}

func fetchRawURL(ctx context.Context, hc *http.Client, rawURL, referer string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 20*1024*1024))
}

func minInt(a, b int) int {
	if a <= 0 {
		return b
	}
	if a < b {
		return a
	}
	return b
}

var organizerProviderPriority = map[string]int{
	"FANZA":     1,
	"MGS":       2,
	"FC2":       3,
	"SOD":       4,
	"PRESTIGE":  5,
	"JAV321":    6,
	"JAVBUS":    7,
	"JAVDB":     8,
	"DUGA":      9,
	"CARIBBEAN": 10,
	"1PONDO":    11,
	"HEYZO":     12,
}

func organizerProviderRank(provider string) int {
	if r, ok := organizerProviderPriority[strings.ToUpper(strings.TrimSpace(provider))]; ok {
		return r
	}
	return 99
}

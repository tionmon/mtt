package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	encunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/crop"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/parser"
)

type Candidate struct {
	ID         int64  `json:"id,omitempty"`
	SourceType string `json:"source_type"` // local | github | xunlei
	SourceName string `json:"source_name"`
	NumberNorm string `json:"number_norm"`
	PartIndex  int    `json:"part_index"`
	Lang       string `json:"lang"`
	Format     string `json:"format"`
	PathOrURL  string `json:"path_or_url"`
	Score      int    `json:"score"`
}

type SyncStats struct {
	LocalIndexed  int      `json:"local_indexed"`
	GitHubIndexed int      `json:"github_indexed"`
	Errors        []string `json:"errors,omitempty"`
}

type Service struct {
	store       *db.Store
	locker      *fsutil.PathLocker
	cropSvc     *crop.Service
	localTmpDir string
	getSettings func() *config.RuntimeSettings
	onApplied   func(media *db.MediaItem)
}

func NewService(
	store *db.Store,
	locker *fsutil.PathLocker,
	cropSvc *crop.Service,
	localTmpDir string,
	getSettings func() *config.RuntimeSettings,
) *Service {
	return &Service{
		store:       store,
		locker:      locker,
		cropSvc:     cropSvc,
		localTmpDir: localTmpDir,
		getSettings: getSettings,
	}
}

func (s *Service) SetOnAppliedHook(fn func(media *db.MediaItem)) {
	s.onApplied = fn
}

// SyncAllIndexes refreshes Source 1 (local dirs) and Source 2 (GitHub subtitle repos) into SQLite subtitle_index.
func (s *Service) SyncAllIndexes(ctx context.Context) (*SyncStats, error) {
	rt := s.getSettings()
	stats := &SyncStats{}

	for _, dir := range rt.SubtitleLocalDirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		n, err := s.indexLocalDir(dir, rt)
		stats.LocalIndexed += n
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("local %s: %v", dir, err))
		}
	}

	for _, repo := range rt.SubtitleGitHubRepos {
		repo = strings.TrimSpace(repo)
		if repo == "" {
			continue
		}
		n, err := s.indexGitHubRepo(ctx, repo, rt)
		stats.GitHubIndexed += n
		if err != nil {
			stats.Errors = append(stats.Errors, fmt.Sprintf("github %s: %v", repo, err))
		}
	}

	return stats, nil
}

func (s *Service) indexLocalDir(root string, rt *config.RuntimeSettings) (int, error) {
	cleanerCfg := parser.CleanerConfig{Words: rt.CleanerWords, Regexes: rt.CleanerRegexes}
	count := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(d.Name()), "."))
		if !isSubExt(ext) {
			return nil
		}
		parsed := parser.ParsePath(p, cleanerCfg)
		if parsed.Number == "" {
			return nil
		}
		if err := s.store.UpsertSubtitleEntry(&db.SubtitleEntry{
			SourceType: "local",
			SourceName: filepath.Base(root),
			NumberNorm: parsed.Number,
			PartIndex:  parsed.PartIndex,
			Lang:       detectLangTag(d.Name()),
			Format:        ext,
			FilePathOrURL: p,
		}); err == nil {
			count++
		}
		return nil
	})
	return count, err
}

func (s *Service) indexGitHubRepo(ctx context.Context, spec string, rt *config.RuntimeSettings) (int, error) {
	repo := spec
	branch := "main"
	if idx := strings.Index(spec, "@"); idx > 0 {
		repo = strings.TrimSpace(spec[:idx])
		branch = strings.TrimSpace(spec[idx+1:])
	}
	if !strings.Contains(repo, "/") {
		return 0, fmt.Errorf("invalid github repo format %q (expected owner/repo)", spec)
	}

	hc := config.NewHTTPClient(rt.ProxyURL, 25*time.Second)
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/git/trees/%s?recursive=1", repo, url.PathEscape(branch))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "mtt-subtitle-sync/1.0")
	if tok := strings.TrimSpace(rt.SubtitleGitHubToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && branch == "main" {
		// Fallback to master branch if main doesn't exist
		return s.indexGitHubRepo(ctx, repo+"@master", rt)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, err
	}

	cleanerCfg := parser.CleanerConfig{Words: rt.CleanerWords, Regexes: rt.CleanerRegexes}
	count := 0
	for _, node := range payload.Tree {
		if node.Type != "blob" {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(node.Path), "."))
		if !isSubExt(ext) {
			continue
		}
		parsed := parser.ParsePath(node.Path, cleanerCfg)
		if parsed.Number == "" {
			continue
		}
		rawURL := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", repo, branch, escapePathSegments(node.Path))
		if err := s.store.UpsertSubtitleEntry(&db.SubtitleEntry{
			SourceType: "github",
			SourceName: repo,
			NumberNorm: parsed.Number,
			PartIndex:  parsed.PartIndex,
			Lang:       detectLangTag(node.Path),
			Format:        ext,
			FilePathOrURL: rawURL,
		}); err == nil {
			count++
		}
	}
	return count, nil
}

// Search combines Local + GitHub indexed subtitles with live Source 3 (Xunlei public API).
func (s *Service) Search(ctx context.Context, number string, partIndex int, includeXunlei bool) ([]Candidate, error) {
	norm := strings.ToUpper(strings.TrimSpace(number))
	if norm == "" {
		return nil, errors.New("number is required")
	}

	var out []Candidate
	seen := make(map[string]bool)

	// Sources 1 & 2: SQLite index (local + github)
	if entries, err := s.store.FindSubtitlesByNumber(norm); err == nil {
		for _, e := range entries {
			if seen[e.FilePathOrURL] {
				continue
			}
			seen[e.FilePathOrURL] = true
			out = append(out, Candidate{
				ID:         e.ID,
				SourceType: e.SourceType,
				SourceName: e.SourceName,
				NumberNorm: e.NumberNorm,
				PartIndex:  e.PartIndex,
				Lang:       e.Lang,
				Format:     e.Format,
				PathOrURL:  e.FilePathOrURL,
				Score:      scoreSubCandidate(e.SourceType, e.PartIndex, partIndex, e.Lang, e.Format),
			})
		}
	}

	// Source 3: Xunlei public subtitle API (official public endpoint)
	rt := s.getSettings()
	if includeXunlei && rt.SubtitleXunleiEnabled {
		xlCands, _ := s.searchXunlei(ctx, norm, partIndex, rt)
		for _, c := range xlCands {
			if !seen[c.PathOrURL] {
				seen[c.PathOrURL] = true
				out = append(out, c)
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	return out, nil
}

func (s *Service) searchXunlei(ctx context.Context, number string, partIndex int, rt *config.RuntimeSettings) ([]Candidate, error) {
	hc := config.NewHTTPClient(rt.ProxyURL, 15*time.Second)
	u := "https://api-shoulei-ssl.xunlei.com/oracle/subtitle?name=" + url.QueryEscape(number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xunlei HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Code int `json:"code"`
		Data []struct {
			Name      string   `json:"name"`
			Ext       string   `json:"ext"`
			URL       string   `json:"url"`
			Languages []string `json:"languages"`
			Score     float64  `json:"score"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	cleanerCfg := parser.CleanerConfig{Words: rt.CleanerWords, Regexes: rt.CleanerRegexes}
	var out []Candidate
	for _, d := range payload.Data {
		if strings.TrimSpace(d.URL) == "" {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d.Ext), "."))
		if ext == "" {
			ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(d.Name), "."))
		}
		if !isSubExt(ext) {
			continue
		}
		p := parser.ParsePath(d.Name, cleanerCfg)
		// Reject mismatched numbers from fuzzy Xunlei results
		if p.Number != "" && !parser.NumbersMatch(p.Number, number) {
			continue
		}
		lang := detectLangTag(d.Name + " " + strings.Join(d.Languages, " "))
		out = append(out, Candidate{
			SourceType: "xunlei",
			SourceName: d.Name,
			NumberNorm: number,
			PartIndex:  p.PartIndex,
			Lang:       lang,
			Format:     ext,
			PathOrURL:  d.URL,
			Score:      scoreSubCandidate("xunlei", p.PartIndex, partIndex, lang, ext),
		})
	}
	return out, nil
}

// Apply downloads/reads a chosen subtitle candidate, converts to clean UTF-8 (rejecting garbled or non-Chinese files),
// writes alongside the video file, updates NFO <tag>中文字幕</tag> & DB sub_kind, and optionally refreshes poster badge.
func (s *Service) Apply(ctx context.Context, mediaID int64, cand Candidate, redrawBadge bool) (string, error) {
	item, err := s.store.GetMediaByID(mediaID)
	if err != nil {
		return "", err
	}
	if item.VideoPath == "" {
		return "", errors.New("media item has no video_path")
	}

	var raw []byte
	if cand.SourceType == "local" {
		raw, err = os.ReadFile(cand.PathOrURL)
		if err != nil {
			return "", fmt.Errorf("read local subtitle: %w", err)
		}
	} else {
		rt := s.getSettings()
		hc := config.NewHTTPClient(rt.ProxyURL, 25*time.Second)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, cand.PathOrURL, nil)
		if reqErr != nil {
			return "", reqErr
		}
		req.Header.Set("User-Agent", "Mozilla/5.0")
		resp, doErr := hc.Do(req)
		if doErr != nil {
			return "", doErr
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("download subtitle HTTP %d", resp.StatusCode)
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
		if err != nil {
			return "", err
		}
	}

	cleanUTF8, err := NormalizeAndValidateSubtitle(raw)
	if err != nil {
		return "", err
	}

	ext := strings.ToLower(strings.TrimPrefix(cand.Format, "."))
	if !isSubExt(ext) {
		ext = "srt"
	}
	videoDir := filepath.Dir(item.VideoPath)
	videoStem := strings.TrimSuffix(filepath.Base(item.VideoPath), filepath.Ext(item.VideoPath))
	dstSub := filepath.Join(videoDir, videoStem+".zh-cn."+ext)

	unlock := s.locker.Lock(dstSub)
	writeErr := fsutil.AtomicWriteFile(dstSub, cleanUTF8, s.localTmpDir)
	unlock()
	if writeErr != nil {
		return "", writeErr
	}

	// Update DB sub_kind
	if item.SubKind == "embedded" || item.SubKind == "both" {
		item.SubKind = "both"
	} else {
		item.SubKind = "external"
	}
	_, _ = s.store.UpsertMediaItem(item)

	// Append <tag>中文字幕</tag> to NFO if missing
	if item.NFOPath != "" {
		if nfo, err := organizer.ReadNFO(item.NFOPath); err == nil {
			hasTag := false
			for _, t := range nfo.Tags {
				if t == "中文字幕" {
					hasTag = true
					break
				}
			}
			if !hasTag {
				nfo.Tags = append(nfo.Tags, "中文字幕")
				_ = organizer.WriteNFOAtomic(s.locker, item.NFOPath, nfo, s.localTmpDir)
			}
		}
	}

	// Optionally redraw poster badge from clean source (never stacking watermarks!)
	if redrawBadge && s.cropSvc != nil && s.getSettings().BadgeEnabled {
		wantBadge := true
		_, _ = s.cropSvc.ApplyCrop(ctx, item.ID, item.CropPos, 0.6667, "", &wantBadge)
	}

	if s.onApplied != nil {
		s.onApplied(item)
	}
	return dstSub, nil
}

// NormalizeAndValidateSubtitle converts GB18030/Big5/UTF-16/Shift-JIS/UTF-8-BOM payloads
// into clean UTF-8 (no BOM), rejects binary/garbled payloads, and confirms Chinese dialogue presence.
func NormalizeAndValidateSubtitle(raw []byte) ([]byte, error) {
	if len(raw) < 16 {
		return nil, errors.New("subtitle payload too small")
	}

	text, err := decodeToUTF8(raw)
	if err != nil {
		return nil, fmt.Errorf("subtitle encoding decode failed: %w", err)
	}
	// Strip UTF-8 BOM if present
	text = strings.TrimPrefix(text, "\uFEFF")

	// Reject binary or severely garbled text
	badCount := 0
	hanCount := 0
	totalRunes := 0
	for _, r := range text {
		totalRunes++
		if r == unicode.ReplacementChar || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			badCount++
		}
		if unicode.Is(unicode.Han, r) {
			hanCount++
		}
	}
	if totalRunes == 0 {
		return nil, errors.New("empty subtitle after decode")
	}
	if float64(badCount)/float64(totalRunes) > 0.05 {
		return nil, errors.New("subtitle appears garbled or binary; rejected")
	}
	if hanCount < 4 {
		return nil, errors.New("subtitle does not contain Chinese dialogue; rejected")
	}
	return []byte(text), nil
}

func decodeToUTF8(raw []byte) (string, error) {
	// UTF-8 BOM
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		if utf8.Valid(raw[3:]) {
			return string(raw[3:]), nil
		}
	}
	// UTF-16 LE / BE BOM
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		dec := encunicode.UTF16(encunicode.LittleEndian, encunicode.UseBOM).NewDecoder()
		out, _, err := transform.Bytes(dec, raw)
		if err == nil {
			return string(out), nil
		}
	}
	// Already valid UTF-8
	if utf8.Valid(raw) {
		return string(raw), nil
	}
	// Try GB18030 (covers GBK / GB2312)
	if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil && countReplacement(string(out)) == 0 {
		return string(out), nil
	}
	// Try Big5 (Traditional Chinese)
	if out, _, err := transform.Bytes(traditionalchinese.Big5.NewDecoder(), raw); err == nil && countReplacement(string(out)) == 0 {
		return string(out), nil
	}
	// Try Shift-JIS as last fallback (will still be verified for Han content)
	if out, _, err := transform.Bytes(japanese.ShiftJIS.NewDecoder(), raw); err == nil {
		return string(out), nil
	}
	return "", errors.New("unsupported subtitle character encoding")
}

func countReplacement(s string) int {
	n := 0
	for _, r := range s {
		if r == unicode.ReplacementChar {
			n++
		}
	}
	return n
}

func isSubExt(ext string) bool {
	return ext == "srt" || ext == "ass" || ext == "ssa" || ext == "vtt"
}

func detectLangTag(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "cht") || strings.Contains(lower, "zh-tw") || strings.Contains(lower, "繁"):
		return "zh-tw"
	case strings.Contains(lower, "chs") || strings.Contains(lower, "zh-cn") || strings.Contains(lower, "简") || strings.Contains(lower, "中"):
		return "zh-cn"
	default:
		return "zh-cn"
	}
}

func scoreSubCandidate(srcType string, candPart, wantPart int, lang, format string) int {
	score := 0
	switch srcType {
	case "local":
		score += 300
	case "github":
		score += 200
	case "xunlei":
		score += 120
	}
	if wantPart > 0 {
		if candPart == wantPart {
			score += 150
		} else if candPart > 0 {
			score -= 100
		}
	} else if candPart == 0 {
		score += 40
	}
	if lang == "zh-cn" {
		score += 30
	}
	if format == "ass" || format == "srt" {
		score += 20
	}
	return score
}

func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

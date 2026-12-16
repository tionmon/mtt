package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/fsutil"
	_ "modernc.org/sqlite"
)

type Store struct {
	path      string
	backupDir string
	writeDB   *sql.DB
	readDB    *sql.DB
	writeMu   sync.Mutex
}

// Open opens a WAL-mode SQLite database with separate write (1 conn) and read (8 conns) pools,
// protects against schema downgrade, and automatically creates a VACUUM INTO backup before migrations.
func Open(dbPath, backupDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	if backupDir != "" {
		_ = os.MkdirAll(backupDir, 0o755)
	}

	dsn := buildSQLiteDSN(dbPath)
	wdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)

	rdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = wdb.Close()
		return nil, err
	}
	rdb.SetMaxOpenConns(8)
	rdb.SetMaxIdleConns(4)

	s := &Store{
		path:      dbPath,
		backupDir: backupDir,
		writeDB:   wdb,
		readDB:    rdb,
	}

	if err := s.initPragmas(); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.migrate(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func buildSQLiteDSN(dbPath string) string {
	slashed := filepath.ToSlash(dbPath)
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "synchronous(NORMAL)")
	return "file:" + slashed + "?" + q.Encode()
}

func (s *Store) initPragmas() error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=10000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := s.writeDB.Exec(p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error {
	var err1, err2 error
	if s.readDB != nil {
		err1 = s.readDB.Close()
	}
	if s.writeDB != nil {
		err2 = s.writeDB.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

func (s *Store) DBPath() string { return s.path }

func (s *Store) migrate() error {
	var exists int
	err := s.writeDB.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&exists)
	if err != nil {
		return err
	}
	currentVersion := 0
	if exists > 0 {
		_ = s.writeDB.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
	}

	if currentVersion > LatestSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than binary supported version %d; please upgrade mtt", currentVersion, LatestSchemaVersion)
	}

	pending := false
	for _, m := range migrations {
		if m.Version > currentVersion {
			pending = true
			break
		}
	}
	if !pending {
		return nil
	}

	// Pre-migration VACUUM INTO backup if existing DB has data.
	if currentVersion > 0 && s.backupDir != "" {
		preFile := filepath.Join(s.backupDir, fmt.Sprintf("mtt-pre-migrate-v%d-%s.db", currentVersion, time.Now().Format("20060102-150405")))
		if _, err := s.BackupTo(context.Background(), preFile); err != nil {
			return fmt.Errorf("pre-migration backup failed: %w", err)
		}
	}

	for _, m := range migrations {
		if m.Version <= currentVersion {
			continue
		}
		tx, err := s.writeDB.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(m.SQL); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration v%d (%s) failed: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO schema_migrations(version, name) VALUES(?, ?)`, m.Version, m.Name); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// BackupTo creates a consistent WAL-safe snapshot using SQLite VACUUM INTO.
func (s *Store) BackupTo(ctx context.Context, dstPath string) (string, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if dstPath == "" {
		dstPath = filepath.Join(s.backupDir, fmt.Sprintf("mtt-backup-%s.db", time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return "", err
	}
	// VACUUM INTO refuses to overwrite existing files; append uniqueness suffix if needed.
	if _, err := os.Stat(dstPath); err == nil {
		ext := filepath.Ext(dstPath)
		base := strings.TrimSuffix(dstPath, ext)
		dstPath = fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano()%100000, ext)
	}
	escaped := strings.ReplaceAll(filepath.ToSlash(dstPath), "'", "''")
	if _, err := s.writeDB.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return "", err
	}
	return dstPath, nil
}

// BackupNow creates a tagged VACUUM INTO snapshot in backupDir and prunes old backups.
func (s *Store) BackupNow(tag string, keepCount int) (string, error) {
	if tag == "" {
		tag = "backup"
	}
	dst := filepath.Join(s.backupDir, fmt.Sprintf("mtt-%s-%s.db", tag, time.Now().Format("20060102-150405")))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := s.BackupTo(ctx, dst)
	if err != nil {
		return "", err
	}
	s.PruneBackups(keepCount)
	return out, nil
}

// PruneBackups keeps the newest keepCount backup files in backupDir.
func (s *Store) PruneBackups(keepCount int) int {
	if keepCount <= 0 || s.backupDir == "" {
		return 0
	}
	entries, err := os.ReadDir(s.backupDir)
	if err != nil {
		return 0
	}
	type item struct {
		path string
		mod  time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{path: filepath.Join(s.backupDir, e.Name()), mod: fi.ModTime()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	removed := 0
	for i := keepCount; i < len(list); i++ {
		if os.Remove(list[i].path) == nil {
			removed++
		}
	}
	return removed
}

// DBFileSizes returns main database and WAL file sizes in bytes.
func (s *Store) DBFileSizes() (mainBytes int64, walBytes int64) {
	if fi, err := os.Stat(s.path); err == nil {
		mainBytes = fi.Size()
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		walBytes = fi.Size()
	}
	return mainBytes, walBytes
}

// ---------- Settings ----------

const runtimeSettingsKey = "runtime_settings_v1"

func (s *Store) LoadRuntimeSettings(bootstrap *config.Bootstrap) (*config.RuntimeSettings, error) {
	defaults := config.DefaultRuntimeSettings(bootstrap)
	var raw string
	err := s.readDB.QueryRow(`SELECT value FROM settings WHERE key = ?`, runtimeSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		if saveErr := s.SaveRuntimeSettings(defaults); saveErr != nil {
			return defaults, saveErr
		}
		return defaults, nil
	}
	if err != nil {
		return defaults, err
	}
	merged := *defaults
	if err := json.Unmarshal([]byte(raw), &merged); err != nil {
		return defaults, err
	}
	if merged.WorkerCount <= 0 {
		merged.WorkerCount = defaults.WorkerCount
	}
	if merged.TrailerIdleTimeoutSec <= 0 {
		merged.TrailerIdleTimeoutSec = 30
	}
	if merged.TrailerCooldownMinutes <= 0 {
		merged.TrailerCooldownMinutes = 30
	}
	if len(merged.TrailerQualityOrder) == 0 {
		merged.TrailerQualityOrder = defaults.TrailerQualityOrder
	}
	if merged.GenreSubstitutions == nil {
		merged.GenreSubstitutions = map[string]string{}
	}
	return &merged, nil
}

func (s *Store) GetSetting(key string) (string, bool, error) {
	var raw string
	err := s.readDB.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

func (s *Store) SetSetting(key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`
INSERT INTO settings(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=CURRENT_TIMESTAMP
`, key, value)
	return err
}

func (s *Store) SaveRuntimeSettings(cfg *config.RuntimeSettings) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.writeDB.Exec(`
INSERT INTO settings(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=CURRENT_TIMESTAMP
`, runtimeSettingsKey, string(b))
	return err
}

// ---------- Users ----------

func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.readDB.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(username, passwordHash string) (*User, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.Exec(`INSERT INTO users(username, password_hash) VALUES(?, ?)`, username, passwordHash)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, PasswordHash: passwordHash, CreatedAt: time.Now()}, nil
}

func (s *Store) GetUserByUsername(username string) (*User, error) {
	u := &User{}
	err := s.readDB.QueryRow(`SELECT id, username, password_hash, created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return u, nil
}

// ---------- Libraries ----------

func (s *Store) ListLibraries() ([]Library, error) {
	rows, err := s.readDB.Query(`
SELECT id, name, source_dir, target_dir, organize_mode, watch_mode, poll_interval_sec,
       trailer_mode, naming_template, metadata_dir, provider_filter, exclude_dirs,
       cleanup_junk, write_emby_backdrops, min_video_size_mb, wash_policy, wash_whitelist,
       enabled, created_at, updated_at
FROM libraries ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Library
	for rows.Next() {
		lib, err := scanLibrary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, lib)
	}
	return out, rows.Err()
}

func (s *Store) GetLibrary(id int64) (*Library, error) {
	row := s.readDB.QueryRow(`
SELECT id, name, source_dir, target_dir, organize_mode, watch_mode, poll_interval_sec,
       trailer_mode, naming_template, metadata_dir, provider_filter, exclude_dirs,
       cleanup_junk, write_emby_backdrops, min_video_size_mb, wash_policy, wash_whitelist,
       enabled, created_at, updated_at
FROM libraries WHERE id = ?`, id)
	lib, err := scanLibrary(row)
	if err != nil {
		return nil, err
	}
	return &lib, nil
}

func (s *Store) CreateLibrary(lib *Library) (*Library, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	normalizeLibraryDefaults(lib)
	exJSON, _ := json.Marshal(lib.ExcludeDirs)
	wpJSON, _ := json.Marshal(lib.WashPolicy)
	wlJSON, _ := json.Marshal(lib.WashWhitelist)

	res, err := s.writeDB.Exec(`
INSERT INTO libraries(
	name, source_dir, target_dir, organize_mode, watch_mode, poll_interval_sec,
	trailer_mode, naming_template, metadata_dir, provider_filter, exclude_dirs,
	cleanup_junk, write_emby_backdrops, min_video_size_mb, wash_policy, wash_whitelist, enabled
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		lib.Name, fsutil.NormalizeNFC(lib.SourceDir), fsutil.NormalizeNFC(lib.TargetDir),
		lib.OrganizeMode, lib.WatchMode, lib.PollIntervalSec, lib.TrailerMode,
		lib.NamingTemplate, fsutil.NormalizeNFC(lib.MetadataDir), lib.ProviderFilter,
		string(exJSON), boolToInt(lib.CleanupJunk), boolToInt(lib.WriteEmbyBackdrops),
		lib.MinVideoSizeMB, string(wpJSON), string(wlJSON), boolToInt(lib.Enabled),
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetLibrary(id)
}

func (s *Store) UpdateLibrary(lib *Library) (*Library, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	normalizeLibraryDefaults(lib)
	exJSON, _ := json.Marshal(lib.ExcludeDirs)
	wpJSON, _ := json.Marshal(lib.WashPolicy)
	wlJSON, _ := json.Marshal(lib.WashWhitelist)

	_, err := s.writeDB.Exec(`
UPDATE libraries SET
	name=?, source_dir=?, target_dir=?, organize_mode=?, watch_mode=?, poll_interval_sec=?,
	trailer_mode=?, naming_template=?, metadata_dir=?, provider_filter=?, exclude_dirs=?,
	cleanup_junk=?, write_emby_backdrops=?, min_video_size_mb=?, wash_policy=?, wash_whitelist=?,
	enabled=?, updated_at=CURRENT_TIMESTAMP
WHERE id=?`,
		lib.Name, fsutil.NormalizeNFC(lib.SourceDir), fsutil.NormalizeNFC(lib.TargetDir),
		lib.OrganizeMode, lib.WatchMode, lib.PollIntervalSec, lib.TrailerMode,
		lib.NamingTemplate, fsutil.NormalizeNFC(lib.MetadataDir), lib.ProviderFilter,
		string(exJSON), boolToInt(lib.CleanupJunk), boolToInt(lib.WriteEmbyBackdrops),
		lib.MinVideoSizeMB, string(wpJSON), string(wlJSON), boolToInt(lib.Enabled), lib.ID,
	)
	if err != nil {
		return nil, err
	}
	return s.GetLibrary(lib.ID)
}

func (s *Store) DeleteLibrary(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`DELETE FROM libraries WHERE id = ?`, id)
	return err
}

func normalizeLibraryDefaults(lib *Library) {
	if lib.OrganizeMode == "" {
		lib.OrganizeMode = "hardlink"
	}
	if lib.WatchMode == "" {
		lib.WatchMode = "poll"
	}
	if lib.PollIntervalSec <= 0 {
		lib.PollIntervalSec = 60
	}
	if lib.TrailerMode == "" {
		lib.TrailerMode = "dynamic_strm"
	}
	if lib.NamingTemplate == "" {
		lib.NamingTemplate = "{first_actor}/{number}/{number}"
	}
	if lib.ExcludeDirs == nil {
		lib.ExcludeDirs = []string{}
	}
	if lib.WashWhitelist == nil {
		lib.WashWhitelist = []string{}
	}
	if lib.WashPolicy.WeightUncensored == 0 && lib.WashPolicy.Weight1080P == 0 && lib.WashPolicy.Weight4K == 0 {
		lib.WashPolicy = DefaultWashPolicy()
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLibrary(sc rowScanner) (Library, error) {
	var l Library
	var exJSON, wpJSON, wlJSON string
	var cleanupJunk, writeBackdrops, enabled int
	err := sc.Scan(
		&l.ID, &l.Name, &l.SourceDir, &l.TargetDir, &l.OrganizeMode, &l.WatchMode, &l.PollIntervalSec,
		&l.TrailerMode, &l.NamingTemplate, &l.MetadataDir, &l.ProviderFilter, &exJSON,
		&cleanupJunk, &writeBackdrops, &l.MinVideoSizeMB, &wpJSON, &wlJSON,
		&enabled, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		return l, err
	}
	l.CleanupJunk = cleanupJunk != 0
	l.WriteEmbyBackdrops = writeBackdrops != 0
	l.Enabled = enabled != 0
	_ = json.Unmarshal([]byte(exJSON), &l.ExcludeDirs)
	l.WashPolicy = DefaultWashPolicy()
	_ = json.Unmarshal([]byte(wpJSON), &l.WashPolicy)
	_ = json.Unmarshal([]byte(wlJSON), &l.WashWhitelist)
	if l.ExcludeDirs == nil {
		l.ExcludeDirs = []string{}
	}
	if l.WashWhitelist == nil {
		l.WashWhitelist = []string{}
	}
	return l, nil
}

// ---------- MediaItems ----------

// UpsertMediaItem persists media metadata while guarding against accidental empty overwrites.
func (s *Store) UpsertMediaItem(item *MediaItem) (*MediaItem, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	item.VideoPath = fsutil.NormalizeNFC(item.VideoPath)
	item.NFOPath = fsutil.NormalizeNFC(item.NFOPath)
	item.NumberNorm = strings.ToUpper(strings.TrimSpace(item.NumberNorm))

	// Metadata empty-overwrite guard: if existing record has valid title/actors and incoming is empty, keep existing.
	var prevTitle, prevActors, prevMeta string
	err := s.writeDB.QueryRow(`SELECT title, actors, metadata_json FROM media_items WHERE video_path = ?`, item.VideoPath).
		Scan(&prevTitle, &prevActors, &prevMeta)
	if err == nil {
		if strings.TrimSpace(item.Title) == "" && strings.TrimSpace(prevTitle) != "" {
			item.Title = prevTitle
		}
		if len(item.Actors) == 0 && prevActors != "" && prevActors != "[]" {
			_ = json.Unmarshal([]byte(prevActors), &item.Actors)
		}
		if (item.MetadataJSON == "" || item.MetadataJSON == "{}") && prevMeta != "" && prevMeta != "{}" {
			item.MetadataJSON = prevMeta
		}
	}

	actorsJSON, _ := json.Marshal(nonNilSlice(item.Actors))
	genresJSON, _ := json.Marshal(nonNilSlice(item.Genres))
	if item.MetadataJSON == "" {
		item.MetadataJSON = "{}"
	}
	if item.SubKind == "" {
		item.SubKind = "none"
	}

	_, err = s.writeDB.Exec(`
INSERT INTO media_items(
	library_id, parsed_number, manual_number, number_norm, provider, provider_id,
	title, original_title, translated_title, summary, original_summary,
	maker, series, label, director, release_date, runtime, score,
	actors, genres, video_path, nfo_path, poster_path, fanart_path, thumb_path, trailer_path,
	part_index, resolution, sub_kind, is_uncensored, file_size, still_count, has_trailer,
	crop_pos, quality_score, emby_item_id, metadata_json
) VALUES(
	?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(video_path) DO UPDATE SET
	library_id=excluded.library_id,
	parsed_number=CASE WHEN excluded.parsed_number != '' THEN excluded.parsed_number ELSE media_items.parsed_number END,
	manual_number=CASE WHEN excluded.manual_number != '' THEN excluded.manual_number ELSE media_items.manual_number END,
	number_norm=excluded.number_norm,
	provider=CASE WHEN excluded.provider != '' THEN excluded.provider ELSE media_items.provider END,
	provider_id=CASE WHEN excluded.provider_id != '' THEN excluded.provider_id ELSE media_items.provider_id END,
	title=CASE WHEN excluded.title != '' THEN excluded.title ELSE media_items.title END,
	original_title=CASE WHEN excluded.original_title != '' THEN excluded.original_title ELSE media_items.original_title END,
	translated_title=CASE WHEN excluded.translated_title != '' THEN excluded.translated_title ELSE media_items.translated_title END,
	summary=CASE WHEN excluded.summary != '' THEN excluded.summary ELSE media_items.summary END,
	original_summary=CASE WHEN excluded.original_summary != '' THEN excluded.original_summary ELSE media_items.original_summary END,
	maker=excluded.maker, series=excluded.series, label=excluded.label, director=excluded.director,
	release_date=excluded.release_date, runtime=excluded.runtime, score=excluded.score,
	actors=excluded.actors, genres=excluded.genres,
	nfo_path=excluded.nfo_path, poster_path=excluded.poster_path, fanart_path=excluded.fanart_path,
	thumb_path=excluded.thumb_path, trailer_path=excluded.trailer_path,
	part_index=excluded.part_index, resolution=excluded.resolution, sub_kind=excluded.sub_kind,
	is_uncensored=excluded.is_uncensored, file_size=excluded.file_size,
	still_count=excluded.still_count, has_trailer=excluded.has_trailer,
	crop_pos=excluded.crop_pos, quality_score=excluded.quality_score,
	emby_item_id=CASE WHEN excluded.emby_item_id != '' THEN excluded.emby_item_id ELSE media_items.emby_item_id END,
	metadata_json=excluded.metadata_json,
	updated_at=CURRENT_TIMESTAMP
`,
		item.LibraryID, item.ParsedNumber, item.ManualNumber, item.NumberNorm, item.Provider, item.ProviderID,
		item.Title, item.OriginalTitle, item.TranslatedTitle, item.Summary, item.OriginalSummary,
		item.Maker, item.Series, item.Label, item.Director, item.ReleaseDate, item.Runtime, item.Score,
		string(actorsJSON), string(genresJSON), item.VideoPath, item.NFOPath, item.PosterPath, item.FanartPath, item.ThumbPath, item.TrailerPath,
		item.PartIndex, item.Resolution, item.SubKind, boolToInt(item.IsUncensored), item.FileSize, item.StillCount, boolToInt(item.HasTrailer),
		item.CropPos, item.QualityScore, item.EmbyItemID, item.MetadataJSON,
	)
	if err != nil {
		return nil, err
	}
	return s.GetMediaByVideoPath(item.VideoPath)
}

const mediaSelectCols = `
id, library_id, parsed_number, manual_number, number_norm, provider, provider_id,
title, original_title, translated_title, summary, original_summary,
maker, series, label, director, release_date, runtime, score,
actors, genres, video_path, nfo_path, poster_path, fanart_path, thumb_path, trailer_path,
part_index, resolution, sub_kind, is_uncensored, file_size, still_count, has_trailer,
crop_pos, quality_score, emby_item_id, metadata_json, created_at, updated_at`

func scanMediaItem(sc rowScanner) (MediaItem, error) {
	var m MediaItem
	var actorsJSON, genresJSON string
	var uncensored, hasTrailer int
	err := sc.Scan(
		&m.ID, &m.LibraryID, &m.ParsedNumber, &m.ManualNumber, &m.NumberNorm, &m.Provider, &m.ProviderID,
		&m.Title, &m.OriginalTitle, &m.TranslatedTitle, &m.Summary, &m.OriginalSummary,
		&m.Maker, &m.Series, &m.Label, &m.Director, &m.ReleaseDate, &m.Runtime, &m.Score,
		&actorsJSON, &genresJSON, &m.VideoPath, &m.NFOPath, &m.PosterPath, &m.FanartPath, &m.ThumbPath, &m.TrailerPath,
		&m.PartIndex, &m.Resolution, &m.SubKind, &uncensored, &m.FileSize, &m.StillCount, &hasTrailer,
		&m.CropPos, &m.QualityScore, &m.EmbyItemID, &m.MetadataJSON, &m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		return m, err
	}
	m.IsUncensored = uncensored != 0
	m.HasTrailer = hasTrailer != 0
	_ = json.Unmarshal([]byte(actorsJSON), &m.Actors)
	_ = json.Unmarshal([]byte(genresJSON), &m.Genres)
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	return m, nil
}

func (s *Store) GetMediaByID(id int64) (*MediaItem, error) {
	m, err := scanMediaItem(s.readDB.QueryRow(`SELECT `+mediaSelectCols+` FROM media_items WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) GetMediaByVideoPath(videoPath string) (*MediaItem, error) {
	m, err := scanMediaItem(s.readDB.QueryRow(`SELECT `+mediaSelectCols+` FROM media_items WHERE video_path = ?`, fsutil.NormalizeNFC(videoPath)))
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) FindMediaByNumber(numberNorm string) ([]MediaItem, error) {
	rows, err := s.readDB.Query(`SELECT `+mediaSelectCols+` FROM media_items WHERE UPPER(number_norm) = UPPER(?) ORDER BY quality_score DESC, id ASC`, strings.TrimSpace(numberNorm))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaItem
	for rows.Next() {
		m, err := scanMediaItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) FindMediaByProviderID(provider, providerID string) (*MediaItem, error) {
	m, err := scanMediaItem(s.readDB.QueryRow(
		`SELECT `+mediaSelectCols+` FROM media_items WHERE LOWER(provider) = LOWER(?) AND LOWER(provider_id) = LOWER(?) ORDER BY updated_at DESC LIMIT 1`,
		strings.TrimSpace(provider), strings.TrimSpace(providerID),
	))
	if err != nil {
		return nil, err
	}
	return &m, nil
}

type MediaFilter struct {
	Query       string
	LibraryID   int64
	SubKind     string
	MissingSub  bool
	MissingArt  bool
	Page        int
	PageSize    int
}

func (s *Store) ListMediaItems(f MediaFilter) ([]MediaItem, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 || f.PageSize > 200 {
		f.PageSize = 30
	}
	var conds []string
	var args []any
	if f.LibraryID > 0 {
		conds = append(conds, "library_id = ?")
		args = append(args, f.LibraryID)
	}
	if q := strings.TrimSpace(fsutil.NormalizeNFC(f.Query)); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(number_norm LIKE ? OR title LIKE ? OR translated_title LIKE ? OR actors LIKE ? OR maker LIKE ? OR video_path LIKE ?)")
		args = append(args, like, like, like, like, like, like)
	}
	if f.SubKind != "" {
		conds = append(conds, "sub_kind = ?")
		args = append(args, f.SubKind)
	}
	if f.MissingSub {
		conds = append(conds, "sub_kind = 'none'")
	}
	if f.MissingArt {
		conds = append(conds, "(poster_path = '' OR still_count = 0)")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.readDB.QueryRow(`SELECT COUNT(1) FROM media_items`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.PageSize
	qArgs := append(append([]any{}, args...), f.PageSize, offset)
	rows, err := s.readDB.Query(`SELECT `+mediaSelectCols+` FROM media_items`+where+` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []MediaItem
	for rows.Next() {
		m, err := scanMediaItem(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

func (s *Store) DeleteMediaItem(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`DELETE FROM media_items WHERE id = ?`, id)
	return err
}

func (s *Store) UpdateMediaEmbyID(numberNorm, embyID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`UPDATE media_items SET emby_item_id = ?, updated_at = CURRENT_TIMESTAMP WHERE UPPER(number_norm) = UPPER(?)`, embyID, numberNorm)
	return err
}

// ---------- Tasks ----------

func (s *Store) CreateTask(t *Task) (*Task, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if t.TaskType == "" {
		t.TaskType = "organize"
	}
	if t.Status == "" {
		t.Status = "pending"
	}
	res, err := s.writeDB.Exec(`
INSERT INTO tasks(
	library_id, media_item_id, task_type, status, parsed_number, manual_number,
	override_url, source_path, target_path, source_fingerprint, dry_run,
	plan_diff_json, log_text, error_msg, retry_count
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.LibraryID, t.MediaItemID, t.TaskType, t.Status, t.ParsedNumber, t.ManualNumber,
		t.OverrideURL, fsutil.NormalizeNFC(t.SourcePath), fsutil.NormalizeNFC(t.TargetPath),
		t.SourceFingerprint, boolToInt(t.DryRun), t.PlanDiffJSON, t.LogText, t.ErrorMsg, t.RetryCount,
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetTask(id)
}

const taskSelectCols = `
id, library_id, media_item_id, task_type, status, parsed_number, manual_number,
override_url, source_path, target_path, source_fingerprint, dry_run,
plan_diff_json, log_text, error_msg, retry_count, created_at, updated_at, finished_at`

func scanTask(sc rowScanner) (Task, error) {
	var t Task
	var dryRun int
	var finished sql.NullTime
	err := sc.Scan(
		&t.ID, &t.LibraryID, &t.MediaItemID, &t.TaskType, &t.Status, &t.ParsedNumber, &t.ManualNumber,
		&t.OverrideURL, &t.SourcePath, &t.TargetPath, &t.SourceFingerprint, &dryRun,
		&t.PlanDiffJSON, &t.LogText, &t.ErrorMsg, &t.RetryCount, &t.CreatedAt, &t.UpdatedAt, &finished,
	)
	if err != nil {
		return t, err
	}
	t.DryRun = dryRun != 0
	if finished.Valid {
		t.FinishedAt = finished.Time
	}
	return t, nil
}

func (s *Store) GetTask(id int64) (*Task, error) {
	t, err := scanTask(s.readDB.QueryRow(`SELECT `+taskSelectCols+` FROM tasks WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) UpdateTask(t *Task) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var finished any
	if !t.FinishedAt.IsZero() {
		finished = t.FinishedAt
	}
	_, err := s.writeDB.Exec(`
UPDATE tasks SET
	media_item_id=?, status=?, parsed_number=?, manual_number=?, override_url=?,
	target_path=?, source_fingerprint=?, plan_diff_json=?, log_text=?, error_msg=?,
	retry_count=?, finished_at=?, updated_at=CURRENT_TIMESTAMP
WHERE id=?`,
		t.MediaItemID, t.Status, t.ParsedNumber, t.ManualNumber, t.OverrideURL,
		fsutil.NormalizeNFC(t.TargetPath), t.SourceFingerprint, t.PlanDiffJSON, t.LogText, t.ErrorMsg,
		t.RetryCount, finished, t.ID,
	)
	return err
}

func (s *Store) AppendTaskLog(id int64, line string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	stamped := fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05"), line)
	_, err := s.writeDB.Exec(`UPDATE tasks SET log_text = log_text || ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, stamped, id)
	return err
}

// MarkRunningTasksInterrupted runs at startup for crash self-healing.
func (s *Store) MarkRunningTasksInterrupted() (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.Exec(`UPDATE tasks SET status = 'interrupted', error_msg = 'interrupted by restart', updated_at = CURRENT_TIMESTAMP WHERE status = 'running'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) HasActiveOrDoneFingerprint(sourcePath, fingerprint string) (bool, error) {
	var n int
	err := s.readDB.QueryRow(`
SELECT COUNT(1) FROM tasks
WHERE source_path = ? AND source_fingerprint = ? AND status IN ('pending', 'running', 'success', 'skipped')
`, fsutil.NormalizeNFC(sourcePath), fingerprint).Scan(&n)
	return n > 0, err
}

type TaskFilter struct {
	Status    string
	TaskType  string
	Query     string
	LibraryID int64
	Page      int
	PageSize  int
}

func (s *Store) ListTasks(f TaskFilter) ([]Task, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 || f.PageSize > 200 {
		f.PageSize = 30
	}
	var conds []string
	var args []any
	if f.Status != "" && f.Status != "all" {
		conds = append(conds, "status = ?")
		args = append(args, f.Status)
	}
	if f.TaskType != "" {
		conds = append(conds, "task_type = ?")
		args = append(args, f.TaskType)
	}
	if f.LibraryID > 0 {
		conds = append(conds, "library_id = ?")
		args = append(args, f.LibraryID)
	}
	if q := strings.TrimSpace(fsutil.NormalizeNFC(f.Query)); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(parsed_number LIKE ? OR manual_number LIKE ? OR source_path LIKE ? OR target_path LIKE ? OR error_msg LIKE ?)")
		args = append(args, like, like, like, like, like)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.readDB.QueryRow(`SELECT COUNT(1) FROM tasks`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.PageSize
	qArgs := append(append([]any{}, args...), f.PageSize, offset)
	rows, err := s.readDB.Query(`SELECT `+taskSelectCols+` FROM tasks`+where+` ORDER BY COALESCE(finished_at, updated_at) DESC, id DESC LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

func (s *Store) ListPendingTasks(limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.readDB.Query(`SELECT `+taskSelectCols+` FROM tasks WHERE status = 'pending' ORDER BY id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---------- Translation Cache ----------

func TranslationCacheKey(engine, from, to, text string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(engine) + "|" + strings.ToLower(from) + "|" + strings.ToLower(to) + "|" + text))
	return hex.EncodeToString(sum[:])
}

func (s *Store) GetTranslationCache(key string) (string, bool) {
	var out string
	err := s.readDB.QueryRow(`SELECT translated_text FROM translation_cache WHERE cache_key = ?`, key).Scan(&out)
	if err != nil || strings.TrimSpace(out) == "" {
		return "", false
	}
	return out, true
}

func (s *Store) SetTranslationCache(key, engine, from, to, src, translated string) error {
	if strings.TrimSpace(translated) == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`
INSERT INTO translation_cache(cache_key, engine, from_lang, to_lang, source_text, translated_text)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(cache_key) DO UPDATE SET translated_text=excluded.translated_text, created_at=CURRENT_TIMESTAMP
`, key, engine, from, to, src, translated)
	return err
}

func (s *Store) ClearTranslationCache() (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.Exec(`DELETE FROM translation_cache`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) CountTranslationCache() int64 {
	var n int64
	_ = s.readDB.QueryRow(`SELECT COUNT(1) FROM translation_cache`).Scan(&n)
	return n
}

// ---------- Trash Records ----------

func (s *Store) CreateTrashRecord(r *TrashRecord) (*TrashRecord, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if r.RelatedJSON == "" {
		r.RelatedJSON = "[]"
	}
	res, err := s.writeDB.Exec(`
INSERT INTO trash_records(media_item_id, number_norm, original_path, trash_path, related_json, hardlink_count, reason, expire_at, restored)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, 0)
`, r.MediaItemID, r.NumberNorm, fsutil.NormalizeNFC(r.OriginalPath), fsutil.NormalizeNFC(r.TrashPath),
		r.RelatedJSON, r.HardlinkCount, r.Reason, r.ExpireAt)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetTrashRecord(id)
}

func (s *Store) GetTrashRecord(id int64) (*TrashRecord, error) {
	var r TrashRecord
	var restored int
	err := s.readDB.QueryRow(`
SELECT id, media_item_id, number_norm, original_path, trash_path, related_json, hardlink_count, reason, expire_at, restored, created_at
FROM trash_records WHERE id = ?`, id).Scan(
		&r.ID, &r.MediaItemID, &r.NumberNorm, &r.OriginalPath, &r.TrashPath,
		&r.RelatedJSON, &r.HardlinkCount, &r.Reason, &r.ExpireAt, &restored, &r.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.Restored = restored != 0
	return &r, nil
}

func (s *Store) ListTrashRecords(includeRestored bool) ([]TrashRecord, error) {
	q := `SELECT id, media_item_id, number_norm, original_path, trash_path, related_json, hardlink_count, reason, expire_at, restored, created_at FROM trash_records`
	if !includeRestored {
		q += ` WHERE restored = 0`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.readDB.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrashRecord
	for rows.Next() {
		var r TrashRecord
		var restored int
		if err := rows.Scan(&r.ID, &r.MediaItemID, &r.NumberNorm, &r.OriginalPath, &r.TrashPath,
			&r.RelatedJSON, &r.HardlinkCount, &r.Reason, &r.ExpireAt, &restored, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Restored = restored != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) MarkTrashRestored(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`UPDATE trash_records SET restored = 1 WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteTrashRecord(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`DELETE FROM trash_records WHERE id = ?`, id)
	return err
}

// ---------- Subtitle Index ----------

func (s *Store) UpsertSubtitleEntry(e *SubtitleEntry) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`
INSERT INTO subtitle_index(source_type, source_name, number_norm, part_index, lang, format, file_path_or_url, sha256)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(source_type, file_path_or_url) DO UPDATE SET
	source_name=excluded.source_name, number_norm=excluded.number_norm, part_index=excluded.part_index,
	lang=excluded.lang, format=excluded.format, sha256=excluded.sha256, updated_at=CURRENT_TIMESTAMP
`, e.SourceType, e.SourceName, strings.ToUpper(e.NumberNorm), e.PartIndex, e.Lang, e.Format, e.FilePathOrURL, e.SHA256)
	return err
}

func (s *Store) FindSubtitlesByNumber(numberNorm string) ([]SubtitleEntry, error) {
	rows, err := s.readDB.Query(`
SELECT id, source_type, source_name, number_norm, part_index, lang, format, file_path_or_url, sha256, updated_at
FROM subtitle_index WHERE UPPER(number_norm) = UPPER(?) ORDER BY source_type ASC, part_index ASC
`, strings.TrimSpace(numberNorm))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubtitleEntry
	for rows.Next() {
		var e SubtitleEntry
		if err := rows.Scan(&e.ID, &e.SourceType, &e.SourceName, &e.NumberNorm, &e.PartIndex, &e.Lang, &e.Format, &e.FilePathOrURL, &e.SHA256, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) CountSubtitles() int64 {
	var n int64
	_ = s.readDB.QueryRow(`SELECT COUNT(1) FROM subtitle_index`).Scan(&n)
	return n
}

func (s *Store) ClearSubtitlesBySource(sourceType string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if sourceType == "" {
		_, err := s.writeDB.Exec(`DELETE FROM subtitle_index`)
		return err
	}
	_, err := s.writeDB.Exec(`DELETE FROM subtitle_index WHERE source_type = ?`, sourceType)
	return err
}

// ---------- Audit Issues ----------

func (s *Store) ReplaceOpenAuditIssues(issues []AuditIssue) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.writeDB.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM audit_issues WHERE status = 'open'`); err != nil {
		_ = tx.Rollback()
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO audit_issues(media_item_id, issue_type, severity, target_path, detail_json, status) VALUES(?, ?, ?, ?, ?, 'open')`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, it := range issues {
		if it.DetailJSON == "" {
			it.DetailJSON = "{}"
		}
		if _, err := stmt.Exec(it.MediaItemID, it.IssueType, it.Severity, fsutil.NormalizeNFC(it.TargetPath), it.DetailJSON); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListAuditIssues(status string) ([]AuditIssue, error) {
	q := `SELECT id, media_item_id, issue_type, severity, target_path, detail_json, status, detected_at FROM audit_issues`
	var args []any
	if status != "" && status != "all" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY detected_at DESC, id DESC`
	rows, err := s.readDB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditIssue
	for rows.Next() {
		var it AuditIssue
		if err := rows.Scan(&it.ID, &it.MediaItemID, &it.IssueType, &it.Severity, &it.TargetPath, &it.DetailJSON, &it.Status, &it.DetectedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) GetAuditIssue(id int64) (*AuditIssue, error) {
	var it AuditIssue
	err := s.readDB.QueryRow(`SELECT id, media_item_id, issue_type, severity, target_path, detail_json, status, detected_at FROM audit_issues WHERE id = ?`, id).
		Scan(&it.ID, &it.MediaItemID, &it.IssueType, &it.Severity, &it.TargetPath, &it.DetailJSON, &it.Status, &it.DetectedAt)
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Store) UpdateAuditIssueStatus(id int64, status string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.writeDB.Exec(`UPDATE audit_issues SET status = ? WHERE id = ?`, status, id)
	return err
}

// ---------- Event Logs ----------

func (s *Store) AddEventLog(module, level, message string, meta any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	metaJSON := "{}"
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			metaJSON = string(b)
		}
	}
	_, _ = s.writeDB.Exec(`INSERT INTO event_logs(module, level, message, meta_json) VALUES(?, ?, ?, ?)`, module, level, message, metaJSON)
}

func (s *Store) ListEventLogs(module string, limit int) ([]EventLog, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	q := `SELECT id, module, level, message, meta_json, created_at FROM event_logs`
	var args []any
	if module != "" && module != "all" {
		q += ` WHERE module = ?`
		args = append(args, module)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.readDB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventLog
	for rows.Next() {
		var l EventLog
		if err := rows.Scan(&l.ID, &l.Module, &l.Level, &l.Message, &l.MetaJSON, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PruneEventLogs retains the newest keep rows and deletes older rows to prevent unbounded DB growth.
func (s *Store) PruneEventLogs(keep int) (int64, error) {
	if keep <= 0 {
		keep = 5000
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.Exec(`
DELETE FROM event_logs
WHERE id NOT IN (SELECT id FROM event_logs ORDER BY id DESC LIMIT ?)
`, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountEventLogsSince returns how many log entries a module recorded since the given UTC timestamp.
func (s *Store) CountEventLogsSince(module string, since time.Time) int64 {
	var n int64
	_ = s.readDB.QueryRow(
		`SELECT COUNT(1) FROM event_logs WHERE module = ? AND created_at >= ?`,
		module, since.UTC().Format("2006-01-02 15:04:05"),
	).Scan(&n)
	return n
}

// ReadDB exposes the read-only pool for aggregate stats queries.
func (s *Store) ReadDB() *sql.DB { return s.readDB }

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

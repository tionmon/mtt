package db

const LatestSchemaVersion = 1

type migration struct {
	Version int
	Name    string
	SQL     string
}

var migrations = []migration{
	{
		Version: 1,
		Name:    "initial_schema",
		SQL: `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS libraries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	source_dir TEXT NOT NULL,
	target_dir TEXT NOT NULL,
	organize_mode TEXT NOT NULL DEFAULT 'hardlink',
	watch_mode TEXT NOT NULL DEFAULT 'poll',
	poll_interval_sec INTEGER NOT NULL DEFAULT 60,
	trailer_mode TEXT NOT NULL DEFAULT 'dynamic_strm',
	naming_template TEXT NOT NULL DEFAULT '{first_actor}/{number}/{number}',
	metadata_dir TEXT NOT NULL DEFAULT '',
	provider_filter TEXT NOT NULL DEFAULT '',
	exclude_dirs TEXT NOT NULL DEFAULT '[]',
	cleanup_junk INTEGER NOT NULL DEFAULT 0,
	write_emby_backdrops INTEGER NOT NULL DEFAULT 1,
	min_video_size_mb INTEGER NOT NULL DEFAULT 150,
	wash_policy TEXT NOT NULL DEFAULT '{}',
	wash_whitelist TEXT NOT NULL DEFAULT '[]',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS media_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	library_id INTEGER NOT NULL DEFAULT 0,
	parsed_number TEXT NOT NULL DEFAULT '',
	manual_number TEXT NOT NULL DEFAULT '',
	number_norm TEXT NOT NULL,
	provider TEXT NOT NULL DEFAULT '',
	provider_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	original_title TEXT NOT NULL DEFAULT '',
	translated_title TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	original_summary TEXT NOT NULL DEFAULT '',
	maker TEXT NOT NULL DEFAULT '',
	series TEXT NOT NULL DEFAULT '',
	label TEXT NOT NULL DEFAULT '',
	director TEXT NOT NULL DEFAULT '',
	release_date TEXT NOT NULL DEFAULT '',
	runtime INTEGER NOT NULL DEFAULT 0,
	score REAL NOT NULL DEFAULT 0,
	actors TEXT NOT NULL DEFAULT '[]',
	genres TEXT NOT NULL DEFAULT '[]',
	video_path TEXT NOT NULL UNIQUE,
	nfo_path TEXT NOT NULL DEFAULT '',
	poster_path TEXT NOT NULL DEFAULT '',
	fanart_path TEXT NOT NULL DEFAULT '',
	thumb_path TEXT NOT NULL DEFAULT '',
	trailer_path TEXT NOT NULL DEFAULT '',
	part_index INTEGER NOT NULL DEFAULT 0,
	resolution TEXT NOT NULL DEFAULT '',
	sub_kind TEXT NOT NULL DEFAULT 'none',
	is_uncensored INTEGER NOT NULL DEFAULT 0,
	file_size INTEGER NOT NULL DEFAULT 0,
	still_count INTEGER NOT NULL DEFAULT 0,
	has_trailer INTEGER NOT NULL DEFAULT 0,
	crop_pos REAL NOT NULL DEFAULT -1,
	quality_score INTEGER NOT NULL DEFAULT 0,
	emby_item_id TEXT NOT NULL DEFAULT '',
	metadata_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_media_number ON media_items(number_norm);
CREATE INDEX IF NOT EXISTS idx_media_library ON media_items(library_id);
CREATE INDEX IF NOT EXISTS idx_media_updated ON media_items(updated_at DESC);

CREATE TABLE IF NOT EXISTS tasks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	library_id INTEGER NOT NULL DEFAULT 0,
	media_item_id INTEGER NOT NULL DEFAULT 0,
	task_type TEXT NOT NULL DEFAULT 'organize',
	status TEXT NOT NULL DEFAULT 'pending',
	parsed_number TEXT NOT NULL DEFAULT '',
	manual_number TEXT NOT NULL DEFAULT '',
	override_url TEXT NOT NULL DEFAULT '',
	source_path TEXT NOT NULL,
	target_path TEXT NOT NULL DEFAULT '',
	source_fingerprint TEXT NOT NULL DEFAULT '',
	dry_run INTEGER NOT NULL DEFAULT 0,
	plan_diff_json TEXT NOT NULL DEFAULT '',
	log_text TEXT NOT NULL DEFAULT '',
	error_msg TEXT NOT NULL DEFAULT '',
	retry_count INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_source ON tasks(source_path);
CREATE INDEX IF NOT EXISTS idx_tasks_updated ON tasks(updated_at DESC);

CREATE TABLE IF NOT EXISTS trash_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL DEFAULT 0,
	number_norm TEXT NOT NULL DEFAULT '',
	original_path TEXT NOT NULL,
	trash_path TEXT NOT NULL,
	related_json TEXT NOT NULL DEFAULT '[]',
	hardlink_count INTEGER NOT NULL DEFAULT 1,
	reason TEXT NOT NULL DEFAULT '',
	expire_at DATETIME NOT NULL,
	restored INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_trash_expire ON trash_records(expire_at);

CREATE TABLE IF NOT EXISTS subtitle_index (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source_type TEXT NOT NULL,
	source_name TEXT NOT NULL DEFAULT '',
	number_norm TEXT NOT NULL,
	part_index INTEGER NOT NULL DEFAULT 0,
	lang TEXT NOT NULL DEFAULT 'zh-CN',
	format TEXT NOT NULL DEFAULT 'srt',
	file_path_or_url TEXT NOT NULL,
	sha256 TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(source_type, file_path_or_url)
);
CREATE INDEX IF NOT EXISTS idx_sub_number ON subtitle_index(number_norm);

CREATE TABLE IF NOT EXISTS translation_cache (
	cache_key TEXT PRIMARY KEY,
	engine TEXT NOT NULL,
	from_lang TEXT NOT NULL,
	to_lang TEXT NOT NULL,
	source_text TEXT NOT NULL,
	translated_text TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS audit_issues (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL DEFAULT 0,
	issue_type TEXT NOT NULL,
	severity TEXT NOT NULL DEFAULT 'warning',
	target_path TEXT NOT NULL,
	detail_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'open',
	detected_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_audit_status ON audit_issues(status);

CREATE TABLE IF NOT EXISTS event_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	module TEXT NOT NULL,
	level TEXT NOT NULL,
	message TEXT NOT NULL,
	meta_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_logs_created ON event_logs(created_at DESC);
`,
	},
}

package db

import "time"

type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type WashPolicy struct {
	Enabled             bool     `json:"enabled"`
	AutoApply           bool     `json:"auto_apply"`
	KeepVersions        int      `json:"keep_versions"`         // 0=replace older, >0=keep up to N
	WeightUncensored    int      `json:"weight_uncensored"`     // e.g. 400
	WeightEmbeddedSub   int      `json:"weight_embedded_sub"`   // e.g. 220
	WeightExternalSub   int      `json:"weight_external_sub"`   // e.g. 200
	Weight4K            int      `json:"weight_4k"`             // e.g. 160
	Weight1080P         int      `json:"weight_1080p"`          // e.g. 100
	Weight720P          int      `json:"weight_720p"`           // e.g. 50
	InheritSubtitles    bool     `json:"inherit_subtitles"`
	ReuseUnchangedAsset bool     `json:"reuse_unchanged_asset"`
	CleanupLowPriority  bool     `json:"cleanup_low_priority"`
	TrashDirOverride    string   `json:"trash_dir_override"`
}

func DefaultWashPolicy() WashPolicy {
	return WashPolicy{
		Enabled:             true,
		AutoApply:           false,
		KeepVersions:        0,
		WeightUncensored:    400,
		WeightEmbeddedSub:   220,
		WeightExternalSub:   200,
		Weight4K:            160,
		Weight1080P:         100,
		Weight720P:          50,
		InheritSubtitles:    true,
		ReuseUnchangedAsset: true,
		CleanupLowPriority:  false,
	}
}

type Library struct {
	ID                 int64      `json:"id"`
	Name               string     `json:"name"`
	SourceDir          string     `json:"source_dir"`
	TargetDir          string     `json:"target_dir"`
	OrganizeMode       string     `json:"organize_mode"` // hardlink | symlink | move | copy | inplace | strm
	WatchMode          string     `json:"watch_mode"`    // fsnotify | poll | off
	PollIntervalSec    int        `json:"poll_interval_sec"`
	TrailerMode        string     `json:"trailer_mode"` // dynamic_strm | static_strm | download_mp4 | off
	NamingTemplate     string     `json:"naming_template"`
	MetadataDir        string     `json:"metadata_dir"`
	ProviderFilter     string     `json:"provider_filter"`
	ExcludeDirs        []string   `json:"exclude_dirs"`
	CleanupJunk        bool       `json:"cleanup_junk"`
	WriteEmbyBackdrops bool       `json:"write_emby_backdrops"`
	MinVideoSizeMB     int        `json:"min_video_size_mb"`
	WashPolicy         WashPolicy `json:"wash_policy"`
	WashWhitelist      []string   `json:"wash_whitelist"`
	Enabled            bool       `json:"enabled"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type MediaItem struct {
	ID              int64     `json:"id"`
	LibraryID       int64     `json:"library_id"`
	ParsedNumber    string    `json:"parsed_number"`
	ManualNumber    string    `json:"manual_number"`
	NumberNorm      string    `json:"number_norm"`
	Provider        string    `json:"provider"`
	ProviderID      string    `json:"provider_id"`
	Title           string    `json:"title"`
	OriginalTitle   string    `json:"original_title"`
	TranslatedTitle string    `json:"translated_title"`
	Summary         string    `json:"summary"`
	OriginalSummary string    `json:"original_summary"`
	Maker           string    `json:"maker"`
	Series          string    `json:"series"`
	Label           string    `json:"label"`
	Director        string    `json:"director"`
	ReleaseDate     string    `json:"release_date"`
	Runtime         int       `json:"runtime"`
	Score           float64   `json:"score"`
	Actors          []string  `json:"actors"`
	Genres          []string  `json:"genres"`
	VideoPath       string    `json:"video_path"`
	NFOPath         string    `json:"nfo_path"`
	PosterPath      string    `json:"poster_path"`
	FanartPath      string    `json:"fanart_path"`
	ThumbPath       string    `json:"thumb_path"`
	TrailerPath     string    `json:"trailer_path"`
	PartIndex       int       `json:"part_index"`
	Resolution      string    `json:"resolution"`
	SubKind         string    `json:"sub_kind"` // none | embedded | external | both
	IsUncensored    bool      `json:"is_uncensored"`
	FileSize        int64     `json:"file_size"`
	StillCount      int       `json:"still_count"`
	HasTrailer      bool      `json:"has_trailer"`
	CropPos         float64   `json:"crop_pos"`
	QualityScore    int       `json:"quality_score"`
	EmbyItemID      string    `json:"emby_item_id"`
	MetadataJSON    string    `json:"metadata_json,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Task struct {
	ID                int64     `json:"id"`
	LibraryID         int64     `json:"library_id"`
	MediaItemID       int64     `json:"media_item_id"`
	TaskType          string    `json:"task_type"` // organize | retranslate | backfill | wash | reorganize
	Status            string    `json:"status"`    // pending | running | success | failed | skipped | cancelled | interrupted | translation_failed
	ParsedNumber      string    `json:"parsed_number"`
	ManualNumber      string    `json:"manual_number"`
	OverrideURL       string    `json:"override_url"`
	SourcePath        string    `json:"source_path"`
	TargetPath        string    `json:"target_path"`
	SourceFingerprint string    `json:"source_fingerprint"`
	DryRun            bool      `json:"dry_run"`
	PlanDiffJSON      string    `json:"plan_diff_json"`
	LogText           string    `json:"log_text"`
	ErrorMsg          string    `json:"error_msg"`
	RetryCount        int       `json:"retry_count"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	FinishedAt        time.Time `json:"finished_at"`
}

type TrashRecord struct {
	ID            int64     `json:"id"`
	MediaItemID   int64     `json:"media_item_id"`
	NumberNorm    string    `json:"number_norm"`
	OriginalPath  string    `json:"original_path"`
	TrashPath     string    `json:"trash_path"`
	RelatedJSON   string    `json:"related_json"`
	HardlinkCount int64     `json:"hardlink_count"`
	Reason        string    `json:"reason"`
	ExpireAt      time.Time `json:"expire_at"`
	Restored      bool      `json:"restored"`
	CreatedAt     time.Time `json:"created_at"`
}

type SubtitleEntry struct {
	ID            int64     `json:"id"`
	SourceType    string    `json:"source_type"` // local | github | xunlei
	SourceName    string    `json:"source_name"`
	NumberNorm    string    `json:"number_norm"`
	PartIndex     int       `json:"part_index"`
	Lang          string    `json:"lang"`
	Format        string    `json:"format"`
	FilePathOrURL string    `json:"file_path_or_url"`
	SHA256        string    `json:"sha256"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type AuditIssue struct {
	ID          int64     `json:"id"`
	MediaItemID int64     `json:"media_item_id"`
	IssueType   string    `json:"issue_type"`
	Severity    string    `json:"severity"` // info | warning | error
	TargetPath  string    `json:"target_path"`
	DetailJSON  string    `json:"detail_json"`
	Status      string    `json:"status"` // open | fixed | ignored
	DetectedAt  time.Time `json:"detected_at"`
}

type EventLog struct {
	ID        int64     `json:"id"`
	Module    string    `json:"module"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
	MetaJSON  string    `json:"meta_json"`
	CreatedAt time.Time `json:"created_at"`
}

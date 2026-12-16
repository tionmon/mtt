package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Bootstrap holds read-only startup configuration loaded from CLI flags,
// environment variables, and optional YAML file.
type Bootstrap struct {
	ListenAddr      string   `yaml:"listen_addr"`
	WebUIListenAddr string   `yaml:"webui_listen_addr"`
	DataDir         string   `yaml:"data_dir"`
	AllowedRoots    []string `yaml:"allowed_roots"`
	PublicBaseURL   string   `yaml:"public_base_url"`
	AuthDisabled    bool     `yaml:"auth_disabled"`
	InitialUser     string   `yaml:"initial_user"`
	InitialPass     string   `yaml:"initial_pass"`
	APIKey          string   `yaml:"api_key"`
	MetaTubeURL     string   `yaml:"metatube_url"`
	MetaTubeToken   string   `yaml:"metatube_token"`
	HTTPProxy       string   `yaml:"http_proxy"`
	HTTPSProxy      string   `yaml:"https_proxy"`
	WorkerCount     int      `yaml:"worker_count"`
	DevMockMetaTube bool     `yaml:"dev_mock_metatube"`
	HMACSecret      string   `yaml:"-"`
}

// RuntimeSettings holds mutable runtime configuration stored in SQLite.
// Values from Bootstrap only pre-populate settings on first startup.
type RuntimeSettings struct {
	MetaTubeURL              string         `json:"metatube_url"`
	MetaTubeToken            string         `json:"metatube_token"`
	ProxyURL                 string         `json:"proxy_url"`
	PublicBaseURL            string         `json:"public_base_url"`
	WorkerCount              int            `json:"worker_count"`
	TranslateEnabled         bool           `json:"translate_enabled"`
	TranslateTitle           bool           `json:"translate_title"`
	TranslateSummary         bool           `json:"translate_summary"`
	TranslateTargetLang      string         `json:"translate_target_lang"`
	TranslatePrimaryEngine   string         `json:"translate_primary_engine"`
	TranslateFallbackEngine  string         `json:"translate_fallback_engine"`
	TranslateTimeoutSec      int            `json:"translate_timeout_sec"`
	TranslateOpenAIURL       string         `json:"translate_openai_url"`
	TranslateOpenAIKey       string         `json:"translate_openai_key"`
	TranslateOpenAIModel     string         `json:"translate_openai_model"`
	TranslateOpenAIPrompt    string         `json:"translate_openai_prompt"`
	TranslateDeepLKey        string         `json:"translate_deepl_key"`
	TranslateDeepLURL        string         `json:"translate_deepl_url"`
	TranslateGoogleKey       string         `json:"translate_google_key"`
	TranslateBaiduAppID      string         `json:"translate_baidu_app_id"`
	TranslateBaiduAppKey     string         `json:"translate_baidu_app_key"`
	BadgeEnabled             bool           `json:"badge_enabled"`
	BadgeURL                 string         `json:"badge_url"`
	ImageMinLongEdge         int            `json:"image_min_long_edge"`
	ImageMinShortEdge        int            `json:"image_min_short_edge"`
	MaxStillsCount           int            `json:"max_stills_count"`
	TrailerProxyMode         bool           `json:"trailer_proxy_mode"`
	TrailerIdleTimeoutSec    int            `json:"trailer_idle_timeout_sec"`
	TrailerCooldownMinutes   int            `json:"trailer_cooldown_minutes"`
	TrailerQualityOrder      []string       `json:"trailer_quality_order"`
	PreviewSheetEnabled      bool           `json:"preview_sheet_enabled"`
	SubtitleLocalDirs        []string       `json:"subtitle_local_dirs"`
	SubtitleGitHubRepos      []string       `json:"subtitle_github_repos"`
	SubtitleGitHubToken      string         `json:"subtitle_github_token"`
	SubtitleXunleiEnabled    bool           `json:"subtitle_xunlei_enabled"`
	SubtitleAutoBackfill     bool           `json:"subtitle_auto_backfill"`
	TrashRetentionDays       int            `json:"trash_retention_days"`
	BackupRetentionCount     int            `json:"backup_retention_count"`
	CleanerWords             []string       `json:"cleaner_words"`
	CleanerRegexes           []string       `json:"cleaner_regexes"`
	JunkExtensions           []string       `json:"junk_extensions"`
	JunkKeywords             []string       `json:"junk_keywords"`
	GenreSubstitutions       map[string]string `json:"genre_substitutions"`
	MediaServerType          string         `json:"media_server_type"` // emby | jellyfin | none
	MediaServerURL           string         `json:"media_server_url"`
	MediaServerAPIKey        string         `json:"media_server_api_key"`
	MediaServerDebounceSec   int            `json:"media_server_debounce_sec"`
	MediaServerAutoActorSync bool           `json:"media_server_auto_actor_sync"`
	QBURL                    string         `json:"qb_url"`
	QBUsername               string         `json:"qb_username"`
	QBPassword               string         `json:"qb_password"`
	QBCategory               string         `json:"qb_category"`
	QBDoneTag                string         `json:"qb_done_tag"`
	QBPollIntervalSec        int            `json:"qb_poll_interval_sec"`
	NotifyChannels           []NotifyChannel `json:"notify_channels"`
}

type NotifyChannel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"` // telegram | feishu | wecom | bark | webhook
	Enabled    bool   `json:"enabled"`
	BatchMode  bool   `json:"batch_mode"` // false=per-item, true=batch summary
	Endpoint   string `json:"endpoint"`
	Token      string `json:"token"`
	ChatID     string `json:"chat_id"`
	SendPoster bool   `json:"send_poster"`
}

func DefaultBootstrap() *Bootstrap {
	return &Bootstrap{
		ListenAddr:    ":9300",
		DataDir:       "./data",
		AllowedRoots:  nil,
		PublicBaseURL: "http://127.0.0.1:9300",
		MetaTubeURL:   "http://127.0.0.1:8080",
		WorkerCount:   3,
	}
}

func LoadBootstrap(configPath string) (*Bootstrap, error) {
	cfg := DefaultBootstrap()

	if configPath != "" {
		raw, err := os.ReadFile(configPath)
		if err == nil {
			if err := yaml.Unmarshal(raw, cfg); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}

	if v := strings.TrimSpace(os.Getenv("MTT_LISTEN")); v != "" {
		cfg.ListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_WEBUI_LISTEN")); v != "" {
		cfg.WebUIListenAddr = v
	} else if v := strings.TrimSpace(os.Getenv("MTT_WEBUI_ADDR")); v != "" {
		cfg.WebUIListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_ALLOWED_ROOTS")); v != "" {
		cfg.AllowedRoots = splitNonEmpty(v, ",")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_PUBLIC_BASE_URL")); v != "" {
		cfg.PublicBaseURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_AUTH_DISABLED")); v != "" {
		cfg.AuthDisabled = parseBool(v)
	}
	if v := strings.TrimSpace(os.Getenv("MTT_USERNAME")); v != "" {
		cfg.InitialUser = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_PASSWORD")); v != "" {
		cfg.InitialPass = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_API_KEY")); v != "" {
		cfg.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_URL")); v != "" {
		cfg.MetaTubeURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("MTT_SERVER_TOKEN")); v != "" {
		cfg.MetaTubeToken = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTP_PROXY")); v != "" {
		cfg.HTTPProxy = v
	}
	if v := strings.TrimSpace(os.Getenv("HTTPS_PROXY")); v != "" {
		cfg.HTTPSProxy = v
	}
	if v := strings.TrimSpace(os.Getenv("MTT_WORKERS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 32 {
			cfg.WorkerCount = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("MTT_DEV_MOCK_METATUBE")); v != "" {
		cfg.DevMockMetaTube = parseBool(v)
	}

	absData, err := filepath.Abs(cfg.DataDir)
	if err == nil {
		cfg.DataDir = absData
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, ".tmp"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "backups"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "cache"), 0o755); err != nil {
		return nil, err
	}

	secret, err := loadOrCreateSecret(filepath.Join(cfg.DataDir, ".hmac_secret"))
	if err != nil {
		return nil, err
	}
	cfg.HMACSecret = secret
	return cfg, nil
}

func DefaultRuntimeSettings(b *Bootstrap) *RuntimeSettings {
	proxyURL := b.HTTPSProxy
	if proxyURL == "" {
		proxyURL = b.HTTPProxy
	}
	workers := b.WorkerCount
	if workers <= 0 {
		workers = 3
	}
	return &RuntimeSettings{
		MetaTubeURL:             b.MetaTubeURL,
		MetaTubeToken:           b.MetaTubeToken,
		ProxyURL:                proxyURL,
		PublicBaseURL:           b.PublicBaseURL,
		WorkerCount:             workers,
		TranslateEnabled:        false,
		TranslateTitle:          true,
		TranslateSummary:        true,
		TranslateTargetLang:     "zh-CN",
		TranslatePrimaryEngine:  "googlefree",
		TranslateFallbackEngine: "",
		TranslateTimeoutSec:     60,
		BadgeEnabled:            true,
		BadgeURL:                "zimu.png",
		ImageMinLongEdge:        640,
		ImageMinShortEdge:       480,
		MaxStillsCount:          15,
		TrailerProxyMode:        true,
		TrailerIdleTimeoutSec:   30,
		TrailerCooldownMinutes:  30,
		TrailerQualityOrder:     []string{"4k", "hhb", "1080p", "hmb", "720p", "mhb", "576p", "540p", "mmb", "480p", "dmb_w", "dmb", "360p", "dm_w", "dm", "288p", "sm_w", "sm", "240p"},
		PreviewSheetEnabled:     false,
		SubtitleXunleiEnabled:   true,
		SubtitleAutoBackfill:    false,
		TrashRetentionDays:      30,
		BackupRetentionCount:    7,
		CleanerWords:            DefaultCleanerWords(),
		CleanerRegexes:          DefaultCleanerRegexes(),
		JunkExtensions:          DefaultJunkExtensions(),
		JunkKeywords:            DefaultJunkKeywords(),
		GenreSubstitutions:      map[string]string{},
		MediaServerType:         "none",
		MediaServerDebounceSec:  15,
		QBDoneTag:               "mtt-done",
		QBPollIntervalSec:       120,
		NotifyChannels:          []NotifyChannel{},
	}
}

func DefaultCleanerWords() []string {
	return []string{
		"hhd800.com@", "hhd800.com", "thzu.cc", "sis001.com", "sehuatang.org",
		"sehuatang.net", "98t.tv", "javdb.com", "javbus.com", "1080p", "2160p",
		"4k60fps", "4k60", "60fps", "h265", "h264", "x264", "x265", "hevc",
		"fullhd", "fhd", "10bit", "第一会所", "色花堂", "草榴社区",
	}
}

func DefaultCleanerRegexes() []string {
	return []string{
		`(?i)\[[a-z0-9.-]+\.(?:com|net|org|cc|tv|me|xyz|info|vip|top|la|io|uk|pw|club|site|casa)\]@?`,
		`(?i)(?:^|[\s_\-\[\(])(?:www\.)?[a-z0-9-]+\.(?:com|net|org|cc|tv|me|xyz|info|vip|top|la|casa)(?:@|[\s_\-\]\)]|$)`,
		`【[^】]{1,24}(?:论坛|社区|网址|地址|发布|首发|会所|堂)[^】]*】`,
	}
}

func DefaultJunkExtensions() []string {
	return []string{
		"txt", "url", "html", "htm", "mht", "mhtml", "md", "log", "cue", "sfv",
		"exe", "msi", "bat", "cmd", "lnk", "torrent", "pdf", "doc", "docx",
		"ini", "bak", "tmp", "diz", "webloc", "website", "apk", "vbs", "scr",
		"hta", "zip", "rar", "7z", "chm",
	}
}

func DefaultJunkKeywords() []string {
	return []string{
		"最新地址", "最新网址", "论坛地址", "永久地址", "地址发布",
		"扫码下载", "扫码安装", "免费扫码", "澳门赌场", "皇冠赌场",
		"第一会所", "宣傳文本", "論壇文宣", "裸秀", "在线影城",
	}
}

// EnsureHMACSecret loads or persists a 256-bit random HMAC secret inside dataDir/.hmac_secret.
func EnsureHMACSecret(dataDir string) (string, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	return loadOrCreateSecret(filepath.Join(dataDir, ".hmac_secret"))
}

func loadOrCreateSecret(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		s := strings.TrimSpace(string(raw))
		if len(s) >= 32 {
			return s, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(s+"\n"), 0o600); err != nil {
		return "", err
	}
	return s, nil
}

func splitNonEmpty(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// IsWebUIDisabled returns true when the optional WebUI listen address is unset or explicitly disabled.
func IsWebUIDisabled(addr string) bool {
	switch strings.ToLower(strings.TrimSpace(addr)) {
	case "", "0", "off", "false", "none", "disabled":
		return true
	default:
		return false
	}
}

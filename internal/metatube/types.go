package metatube

import "time"

type AppInfo struct {
	App       string `json:"app"`
	Version   string `json:"version"`
	LatencyMs int64  `json:"latency_ms"`
}

type ProvidersData struct {
	ActorProviders map[string]string `json:"actor_providers"`
	MovieProviders map[string]string `json:"movie_providers"`
}

type MovieSearchResult struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	ThumbURL    string   `json:"thumb_url"`
	CoverURL    string   `json:"cover_url"`
	Score       float64  `json:"score"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
}

type MovieInfo struct {
	ID                 string   `json:"id"`
	Number             string   `json:"number"`
	Title              string   `json:"title"`
	Summary            string   `json:"summary"`
	Provider           string   `json:"provider"`
	Homepage           string   `json:"homepage"`
	Director           string   `json:"director"`
	Actors             []string `json:"actors"`
	ThumbURL           string   `json:"thumb_url"`
	BigThumbURL        string   `json:"big_thumb_url"`
	CoverURL           string   `json:"cover_url"`
	BigCoverURL        string   `json:"big_cover_url"`
	PreviewVideoURL    string   `json:"preview_video_url"`
	PreviewVideoHLSURL string   `json:"preview_video_hls_url"`
	PreviewImages      []string `json:"preview_images"`
	Maker              string   `json:"maker"`
	Label              string   `json:"label"`
	Series             string   `json:"series"`
	Genres             []string `json:"genres"`
	Score              float64  `json:"score"`
	Runtime            int      `json:"runtime"`
	ReleaseDate        string   `json:"release_date"`
}

type ActorSearchResult struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Homepage string   `json:"homepage"`
	Aliases  []string `json:"aliases"`
	Images   []string `json:"images"`
}

type ActorInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Provider     string   `json:"provider"`
	Homepage     string   `json:"homepage"`
	Summary      string   `json:"summary"`
	Hobby        string   `json:"hobby"`
	Skill        string   `json:"skill"`
	BloodType    string   `json:"blood_type"`
	CupSize      string   `json:"cup_size"`
	Measurements string   `json:"measurements"`
	Nationality  string   `json:"nationality"`
	Height       int      `json:"height"`
	Aliases      []string `json:"aliases"`
	Images       []string `json:"images"`
	Birthday     string   `json:"birthday"`
	DebutDate    string   `json:"debut_date"`
}

type TranslateResult struct {
	From           string `json:"from"`
	To             string `json:"to"`
	TranslatedText string `json:"translated_text"`
}

type ImageOptions struct {
	URL     string
	Ratio   float64 // negative => default 2:3
	Pos     float64 // negative => auto face detect
	Auto    bool
	Badge   string
	Quality int
}

type ImageResult struct {
	Data        []byte
	ContentType string
	Width       int
	Height      int
}

type CacheDomainStats struct {
	Domain    string    `json:"domain"`
	Entries   int64     `json:"entries"`
	Bytes     int64     `json:"bytes"`
	BackoffTo time.Time `json:"backoff_to,omitempty"`
}

package metatube

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MockServer implements a high-fidelity in-memory MetaTube OpenAPI 3.1.1 server
// for automated integration tests and `--dev-mock-metatube` offline demos.
type MockServer struct {
	Server       *httptest.Server
	Token        string
	mu           sync.Mutex
	TranslateCnt int
	Fail429Once  bool
	movies       map[string]MovieInfo
	jpegBackdrop []byte
	jpegPoster   []byte
	jpegStill    []byte
	mp4Bytes     []byte
}

func NewMockServer(token string) *MockServer {
	ms := &MockServer{
		Token:        token,
		movies:       map[string]MovieInfo{},
		jpegBackdrop: makeSampleJPEG(800, 538, color.RGBA{R: 40, G: 90, B: 170, A: 255}),
		jpegPoster:   makeSampleJPEG(540, 810, color.RGBA{R: 180, G: 70, B: 110, A: 255}),
		jpegStill:    makeSampleJPEG(960, 540, color.RGBA{R: 60, G: 140, B: 110, A: 255}),
		mp4Bytes:     append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, bytes.Repeat([]byte("MTT_DEMO_MP4_DATA_"), 2048)...),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", ms.handleRoot)
	mux.HandleFunc("/healthz", ms.handleHealthz)
	mux.HandleFunc("/v1/providers", ms.handleProviders)
	mux.HandleFunc("/v1/movies/search", ms.auth(ms.handleMovieSearch))
	mux.HandleFunc("/v1/movies/", ms.auth(ms.handleMovieInfo))
	mux.HandleFunc("/v1/actors/search", ms.auth(ms.handleActorSearch))
	mux.HandleFunc("/v1/actors/", ms.auth(ms.handleActorInfo))
	mux.HandleFunc("/v1/images/", ms.handleImage)
	mux.HandleFunc("/v1/translate", ms.handleTranslate)
	mux.HandleFunc("/media/still/", ms.handleStill)
	mux.HandleFunc("/media/trailer/", ms.handleTrailerFile)
	mux.HandleFunc("/media/hls/", ms.handleHLS)

	ms.Server = httptest.NewServer(mux)
	ms.seedDefaultMovies()
	return ms
}

func (ms *MockServer) Close() {
	if ms.Server != nil {
		ms.Server.Close()
	}
}

func (ms *MockServer) URL() string { return ms.Server.URL }

func (ms *MockServer) seedDefaultMovies() {
	base := ms.Server.URL
	ms.movies["FANZA:ssis00001"] = MovieInfo{
		ID:              "ssis00001",
		Number:          "SSIS-001",
		Title:           "SSIS-001 「禁欲の果て」・3日間の記録 葵つかさ",
		Summary:         "<p>彼女不在の3日間を描く話題作。</p>",
		Provider:        "FANZA",
		Homepage:        "https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis00001/",
		Director:        "----",
		Actors:          []string{"葵つかさ（28歳）", "乙白さやか"},
		ThumbURL:        base + "/media/still/cover-ssis001.jpg",
		CoverURL:        base + "/media/still/cover-ssis001.jpg",
		BigCoverURL:     base + "/media/still/big-ssis001.jpg",
		PreviewVideoURL: base + "/media/trailer/ssis00001_hhb.mp4",
		PreviewImages: []string{
			base + "/media/still/ssis001-1.jpg",
			base + "/media/still/ssis001-2.jpg",
			base + "/media/still/ssis001-3.jpg",
		},
		Maker:       "S1 NO.1 STYLE",
		Label:       "S1 NO.1 STYLE",
		Series:      "禁欲シリーズ",
		Genres:      []string{"ハイビジョン", "単体作品", "ドラマ"},
		Score:       4.6,
		Runtime:     120,
		ReleaseDate: "2021-02-19T00:00:00Z",
	}
	ms.movies["MGS:200gana-2348"] = MovieInfo{
		ID:                 "200gana-2348",
		Number:             "200GANA-2348",
		Title:              "ナンパTV×PRESTIGE 200GANA-2348",
		Summary:            "素人ナンパシリーズの人気回。",
		Provider:           "MGS",
		Homepage:           "https://www.mgstage.com/product/product_detail/200GANA-2348/",
		Director:           "名無しの監督",
		Actors:             []string{"さやか"},
		CoverURL:           base + "/media/still/cover-gana2348.jpg",
		PreviewVideoHLSURL: base + "/media/hls/gana2348/master.m3u8",
		PreviewImages: []string{
			base + "/media/still/gana-1.jpg",
			base + "/media/still/gana-2.jpg",
		},
		Maker:       "ナンパTV",
		Series:      "GANA",
		Genres:      []string{"素人", "ドキュメンタリー"},
		Score:       4.3,
		Runtime:     65,
		ReleaseDate: "2020-09-12T00:00:00Z",
	}
	// Secondary provider for cross-source still backfill test: JavBus has no stills, FANZA has 3
	ms.movies["JavBus:SSIS-001"] = MovieInfo{
		ID:          "SSIS-001",
		Number:      "SSIS-001",
		Title:       "SSIS-001 3日間",
		Provider:    "JavBus",
		Homepage:    "https://www.javbus.com/SSIS-001",
		Actors:      []string{"葵つかさ"},
		CoverURL:    base + "/media/still/cover-ssis001.jpg",
		Maker:       "S1 NO.1 STYLE",
		ReleaseDate: "2021-02-19T00:00:00Z",
	}
	ms.movies["FC2:1234567"] = MovieInfo{
		ID:          "1234567",
		Number:      "FC2-PPV-1234567",
		Title:       "FC2-PPV-1234567 限定特典映像",
		Summary:     "FC2 特典テスト",
		Provider:    "FC2",
		Homepage:    "https://adult.contents.fc2.com/article/1234567/",
		Actors:      []string{"素人A"},
		CoverURL:    base + "/media/still/cover-fc2.jpg",
		Maker:       "FC2",
		ReleaseDate: "2024-01-15T00:00:00Z",
	}
}

func (ms *MockServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ms.Token != "" {
			if r.Header.Get("Authorization") != "Bearer "+ms.Token {
				writeMockJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": 401, "message": "Unauthorized"}})
				return
			}
		}
		next(w, r)
	}
}

func (ms *MockServer) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"app": "metatube", "version": "v1.4.1-mock"}})
}

func (ms *MockServer) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeMockJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"status": "ok"}})
}

func (ms *MockServer) handleProviders(w http.ResponseWriter, _ *http.Request) {
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": ProvidersData{
			ActorProviders: map[string]string{"Gfriends": "https://github.com/gfriends/gfriends"},
			MovieProviders: map[string]string{
				"FANZA":  "https://www.dmm.co.jp",
				"MGS":    "https://www.mgstage.com",
				"JavBus": "https://www.javbus.com",
			},
		},
	})
}

func (ms *MockServer) handleMovieSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("q")))
	provFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	var out []MovieSearchResult
	for _, m := range ms.movies {
		if provFilter != "" && strings.ToLower(m.Provider) != provFilter {
			continue
		}
		if strings.Contains(strings.ToUpper(m.Number), q) ||
			strings.Contains(strings.ToUpper(m.Homepage), q) ||
			strings.ReplaceAll(strings.ToUpper(m.Number), "-", "") == strings.ReplaceAll(q, "-", "") ||
			(strings.HasPrefix(q, "GANA-") && strings.HasSuffix(strings.ToUpper(m.Number), q)) {
			out = append(out, MovieSearchResult{
				ID: m.ID, Number: m.Number, Title: m.Title, Provider: m.Provider,
				Homepage: m.Homepage, ThumbURL: m.ThumbURL, CoverURL: m.CoverURL,
				Score: m.Score, Actors: m.Actors, ReleaseDate: m.ReleaseDate,
			})
		}
	}
	if len(out) == 0 {
		writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
		return
	}
	writeMockJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (ms *MockServer) handleMovieInfo(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/movies/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	for k, m := range ms.movies {
		if strings.EqualFold(k, parts[0]+":"+parts[1]) {
			writeMockJSON(w, http.StatusOK, map[string]any{"data": m})
			return
		}
	}
	writeMockJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "movie not found"}})
}

func (ms *MockServer) handleActorSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": []ActorSearchResult{
			{
				ID:       "actor-" + q,
				Name:     q,
				Provider: "Gfriends",
				Images:   []string{ms.Server.URL + "/media/still/actor-" + q + ".jpg"},
			},
		},
	})
}

func (ms *MockServer) handleActorInfo(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/actors/")
	parts := strings.SplitN(trimmed, "/", 2)
	name := "Unknown"
	if len(parts) == 2 {
		name = strings.TrimPrefix(parts[1], "actor-")
	}
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": ActorInfo{
			ID:       parts[len(parts)-1],
			Name:     name,
			Provider: "Gfriends",
			Images:   []string{ms.Server.URL + "/media/still/actor-" + name + ".jpg"},
		},
	})
}

func (ms *MockServer) handleImage(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/images/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	kind := parts[0]
	var data []byte
	var iw, ih int
	switch kind {
	case "primary":
		pos, _ := strconv.ParseFloat(r.URL.Query().Get("pos"), 64)
		shade := uint8(150)
		if pos >= 0 && pos <= 1 {
			shade = uint8(50 + pos*180)
		}
		data = makeSampleJPEG(540, 810, color.RGBA{R: shade, G: 80, B: 140, A: 255})
		iw, ih = 540, 810
	case "thumb":
		data = ms.jpegStill
		iw, ih = 960, 540
	default:
		data = ms.jpegBackdrop
		iw, ih = 800, 538
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-MetaTube-Image-Width", strconv.Itoa(iw))
	w.Header().Set("X-MetaTube-Image-Height", strconv.Itoa(ih))
	_, _ = w.Write(data)
}

func (ms *MockServer) handleTranslate(w http.ResponseWriter, r *http.Request) {
	ms.mu.Lock()
	ms.TranslateCnt++
	fail429 := ms.Fail429Once
	if ms.Fail429Once {
		ms.Fail429Once = false
	}
	ms.mu.Unlock()

	if fail429 {
		w.Header().Set("Retry-After", "2")
		writeMockJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"code": 429, "message": "rate limited"}})
		return
	}
	q := r.URL.Query().Get("q")
	to := r.URL.Query().Get("to")
	from := r.URL.Query().Get("from")
	writeMockJSON(w, http.StatusOK, map[string]any{
		"data": TranslateResult{
			From:           from,
			To:             to,
			TranslatedText: "[ZH] " + q,
		},
	})
}

func (ms *MockServer) handleStill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	var sum int
	for i := 0; i < len(r.URL.Path); i++ {
		sum = sum*31 + int(r.URL.Path[i])
	}
	if sum < 0 {
		sum = -sum
	}
	img := makeSampleJPEG(960, 540, color.RGBA{
		R: uint8(30 + (sum*47)%200),
		G: uint8(40 + (sum*73)%190),
		B: uint8(50 + (sum*113)%180),
		A: 255,
	})
	_, _ = w.Write(img)
}

func (ms *MockServer) handleTrailerFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "trailer.mp4", time.Time{}, bytes.NewReader(ms.mp4Bytes))
}

func (ms *MockServer) handleHLS(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		playlist := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXTINF:6.0,\nseg0.ts\n#EXTINF:6.0,\nseg1.ts\n#EXT-X-ENDLIST\n"
		_, _ = w.Write([]byte(playlist))
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	_, _ = w.Write(bytes.Repeat([]byte{0x47, 0x40, 0x00, 0x10}, 1024))
}

func writeMockJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func makeSampleJPEG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 4 {
		for x := 0; x < w; x += 4 {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}

// Helper for ServeContent without importing time twice
func init() { _ = fmt.Sprintf }

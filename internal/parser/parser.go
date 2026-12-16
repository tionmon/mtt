package parser

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/fsutil"
)

var (
	videoExts = map[string]bool{
		"mp4": true, "mkv": true, "avi": true, "wmv": true, "mov": true,
		"flv": true, "ts": true, "m2ts": true, "rmvb": true, "webm": true,
		"iso": true, "m4v": true, "mpg": true, "mpeg": true, "strm": true,
	}
	subExts = map[string]bool{
		"srt": true, "ass": true, "ssa": true, "vtt": true, "sub": true, "idx": true,
	}
	imageExts = map[string]bool{
		"jpg": true, "jpeg": true, "png": true, "webp": true, "gif": true, "bmp": true,
	}

	reDateMeta      = regexp.MustCompile(`\b(?:19|20)\d{2}[-/.]\d{1,2}[-/.]\d{1,2}\b`)
	reDomainAt      = regexp.MustCompile(`(?i)(?:^|[\s_\-\[\(])(?:www\.)?[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,10}@`)
	reLinkHash      = regexp.MustCompile(`(?i)urn:btih:[a-z0-9]+|\|(?:\d{6,}|[a-f0-9]{32})\|`)
	reCodecH26x     = regexp.MustCompile(`(?i)\b[hx][._-]?26[45]\b`)
	reFrameRate     = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(?:8k|4k|2160p|1440p|1080p|720p|480p)?[._\-\s]*(?:120|60|30)\s*(?:fps|帧)(?:$|[\s._\-\]\)])`)
	reResToken      = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(8k|4k|2160p|1440p|1080p|720p|480p)(?:(?:120|60|30)\s*(?:fps|帧))?(?:$|[\s._\-\]\)])`)
	reFC2           = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:fc2[-_\s.]*(?:ppv[-_\s.]*)?|ppv[-_\s.]*)(\d{6,9})(?:$|[^0-9])`)
	reFC2Extra      = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(?:sp|gift|bonus|extra|特典|赠品|花絮)(?:$|[\s._\-\]\)])`)
	reHeydouga      = regexp.MustCompile(`(?i)\bheydouga[-_\s]*(\d{4})[-_\s]+([a-z0-9]+)\b`)
	reTokyoHot      = regexp.MustCompile(`(?i)\btokyo[-_\s]*hot[-_\s]*([a-z]{1,2}\d{3,5})\b`)
	reHeyzo         = regexp.MustCompile(`(?i)\bheyzo[-_\s]*(\d{4})\b`)
	reKin8          = regexp.MustCompile(`(?i)\bkin8(?:tengoku)?[-_\s]*(\d{3,5})\b`)
	reUncensDate    = regexp.MustCompile(`(?:^|[^0-9])(\d{6})([-_])(\d{2,3})(?:$|[^0-9])`)
	reC0930H4610    = regexp.MustCompile(`(?i)\b((?:c0930|h0930|h4610)[-_][a-z]+\d+)\b`)
	rePrefixMaker   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{2,3})([a-z]{2,6})[-_\s](\d{2,6})(?:$|[^0-9])`)
	reAlphaNumLabel = regexp.MustCompile(`(?i)\b([a-z]\d{1,2}[a-z]{0,4})[-_\s]?(\d{3,6})\b`) // e.g., T28-613, S2MBD-012
	reStdCode       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([a-z]{2,10})[-_\s](\d{2,6})(?:$|[^0-9])`)
	reCompactCID    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:h_)?(\d{2,3})([a-z]{2,6})0*(\d{3,5})(?:$|[^0-9])`)
	reCompactCode   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:h_\d+)?([a-z]{2,8})(\d{3,6})(?:$|[^0-9])`)
	rePartNumTrail  = regexp.MustCompile(`(?i)[-_]([1-9])(?:[-_](?:8k|4k|2160p|1440p|1080p|720p|vr|c|ch|u|uc))?$`)
	reWesternDate   = regexp.MustCompile(`(?:^|[^A-Za-z0-9])([A-Za-z][A-Za-z0-9]{2,20})[._-]((?:19|20)\d{2}|\d{2})[._-](\d{1,2})[._-](\d{1,2})(?:$|[^0-9])`)

	rePartCD        = regexp.MustCompile(`(?i)(?:^|[\s._\-])(?:cd|part|disc|vol)[-_\s]?0*(\d{1,3})(?:$|[\s._\-\]\)])`)
	rePartLetterEnd = regexp.MustCompile(`(?i)-([abdef])(?:-c)?$`)
	rePartCC        = regexp.MustCompile(`(?i)-c-c$`)
	reSubTag        = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(c|ch|chs|cht|cn|sub|中字|中文|中文字幕)(?:$|[\s._\-\]\)])`)
	reUncensLeaked  = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(uncensored[._\-\s]?leaked|leaked|leak|流出|无码流出)(?:$|[\s._\-\]\)])`)
	reUncensCrack   = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])(uc|u|crack|破解|无码破解|无码|uncensored|ltx)(?:$|[\s._\-\]\)])`)
	reUCCombo       = regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])uc(?:$|[\s._\-\]\)])`)
	reHTMLTag       = regexp.MustCompile(`<[^>]+>`)
	reZeroWidth     = regexp.MustCompile("[\u200B-\u200F\u202A-\u202E\uFEFF\u00AD]")
	reActorParens   = regexp.MustCompile(`[\(（\[【][^\)）\]】]{1,30}[\)）\]】]`)
	reActorAgeJob   = regexp.MustCompile(`[\s　]+(?:\d{2}歳|\d{2}岁).*$`)
	reMultiSpace    = regexp.MustCompile(`\s{2,}`)
	reInvalidChars  = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
)

// ProtectedAlphaNumLabels are real studio prefixes containing digits that must
// NEVER have their digits stripped as maker prefixes.
var protectedLabels = map[string]bool{
	"T28": true, "S2MBD": true, "S2M": true, "B2B": true, "K9": true, "M2G": true,
	"G1": true, "F1": true, "C2": true, "R18": true, "N0": true, "K0": true,
}

var noisePrefixes = map[string]bool{
	"FULLHD": true, "H264": true, "H265": true, "X264": true, "X265": true,
	"HEVC": true, "1080P": true, "720P": true, "2160P": true, "PART": true,
	"DISC": true, "10BIT": true, "MP4": true, "MKV": true, "AVI": true,
}

type CleanerConfig struct {
	Words          []string
	Regexes        []string
	JunkExtensions []string
	JunkKeywords   []string
}

func DefaultCleanerConfig() CleanerConfig {
	return CleanerConfig{
		Words:          config.DefaultCleanerWords(),
		Regexes:        config.DefaultCleanerRegexes(),
		JunkExtensions: config.DefaultJunkExtensions(),
		JunkKeywords:   config.DefaultJunkKeywords(),
	}
}

type ParseResult struct {
	OriginalName   string   `json:"original_name"`
	CleanedName    string   `json:"cleaned_name"`
	Number         string   `json:"number"`          // canonical normalized number (e.g. SSIS-001, 200GANA-2348, FC2-PPV-1234567)
	ShortNumber    string   `json:"short_number"`    // maker-prefix stripped form (e.g. GANA-2348) or same as Number
	Category       string   `json:"category"`        // censored | uncensored | amateur | fc2 | western | unknown
	PartIndex      int      `json:"part_index"`      // 0=single, 1..N=cd1..cdN
	HasChineseSub  bool     `json:"has_chinese_sub"` // filename or parent dir indicates embedded/hardsub
	IsUncensored   bool     `json:"is_uncensored"`
	IsLeaked       bool     `json:"is_leaked"`
	IsCracked      bool     `json:"is_cracked"`
	IsLTX          bool     `json:"is_ltx"`
	IsExtra        bool     `json:"is_extra"` // FC2 SP / gift / bonus
	IsSTRM         bool     `json:"is_strm"`
	Resolution     string   `json:"resolution"`
	SuffixTags     []string `json:"suffix_tags"`
	FallbackCodes  []string `json:"fallback_codes"`
}

// CleanFileName strips website/forum "psoriasis" clutter, hashes, codec tokens,
// and custom cleaner words/regexes without modifying any file on disk.
func CleanFileName(raw string, cfg CleanerConfig) string {
	s := fsutil.NormalizeNFC(strings.TrimSpace(raw))
	s = reZeroWidth.ReplaceAllString(s, "")
	s = reLinkHash.ReplaceAllString(s, " ")
	s = reDomainAt.ReplaceAllString(s, " ")

	// Apply custom regex rules first (e.g., [hhd800.com]@, 【第一会所】).
	for _, expr := range cfg.Regexes {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			continue
		}
		if re, err := regexp.Compile(expr); err == nil {
			s = re.ReplaceAllString(s, " ")
		}
	}

	// Apply case-insensitive cleaner words.
	lower := strings.ToLower(s)
	for _, w := range cfg.Words {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		wl := strings.ToLower(w)
		for {
			idx := strings.Index(lower, wl)
			if idx < 0 {
				break
			}
			s = s[:idx] + " " + s[idx+len(w):]
			lower = strings.ToLower(s)
		}
	}

	// Remove codec and framerate markers so H.264 / 4K60FPS never trigger part/code false positives.
	s = reCodecH26x.ReplaceAllString(s, " ")
	s = reFrameRate.ReplaceAllString(s, " ")
	s = reMultiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// ParsePath parses a media file path (including parent directory fallback hints).
func ParsePath(fullPath string, cfg CleanerConfig) ParseResult {
	normPath := fsutil.NormalizeNFC(fullPath)
	base := filepath.Base(normPath)
	parent := filepath.Base(filepath.Dir(normPath))
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(base), "."))
	stem := strings.TrimSuffix(base, filepath.Ext(base))

	res := ParseResult{
		OriginalName: base,
		IsSTRM:       ext == "strm",
	}

	// Detect resolution from raw stem before cleaning strips 4K/1080p tokens.
	if m := reResToken.FindStringSubmatch(stem); len(m) > 1 {
		res.Resolution = normalizeResolution(m[1])
	} else if m := reResToken.FindStringSubmatch(parent); len(m) > 1 {
		res.Resolution = normalizeResolution(m[1])
	}

	// Detect LTX / Leaked / Cracked / Uncensored / Chinese sub before stripping.
	checkContext := stem + " " + parent
	if regexp.MustCompile(`(?i)(?:^|[\s._\-\[\(])ltx(?:$|[\s._\-\]\)])`).MatchString(checkContext) {
		res.IsLTX = true
		res.IsUncensored = true
	}
	if reUncensLeaked.MatchString(checkContext) {
		res.IsLeaked = true
		res.IsUncensored = true
	}
	if reUCCombo.MatchString(stem) {
		res.IsUncensored = true
		res.IsCracked = true
		res.HasChineseSub = true
	} else if reUncensCrack.MatchString(checkContext) && !res.IsLeaked {
		res.IsUncensored = true
		if !regexp.MustCompile(`(?i)\buncensored\b`).MatchString(checkContext) {
			res.IsCracked = true
		}
	}

	cleaned := CleanFileName(stem, cfg)
	res.CleanedName = cleaned

	// Part index detection (carefully avoiding H.264, dates, and 100323_01).
	res.PartIndex = detectPartIndex(cleaned, &res.HasChineseSub)

	// Chinese subtitle tag detection (avoiding "xxch" inside normal words).
	if !res.HasChineseSub {
		if hasExplicitSubTag(stem) || hasExplicitSubTag(parent) {
			res.HasChineseSub = true
		}
	}

	// Strip part markers and dates before extracting number (keep western date check first).
	forCode := rePartCD.ReplaceAllString(cleaned, " ")
	forCode = strings.TrimSpace(forCode)

	extractNumber(forCode, &res)

	// FC2 extras (SP / gift / bonus).
	if res.Category == "fc2" && reFC2Extra.MatchString(stem) {
		res.IsExtra = true
	}

	// Build normalized suffix tags in deterministic order.
	if res.HasChineseSub {
		res.SuffixTags = append(res.SuffixTags, "C")
	}
	if res.IsLTX {
		res.SuffixTags = append(res.SuffixTags, "LTX")
	} else if res.IsLeaked {
		res.SuffixTags = append(res.SuffixTags, "LEAK")
	} else if res.IsCracked {
		res.SuffixTags = append(res.SuffixTags, "U")
	}
	if res.Resolution != "" {
		res.SuffixTags = append(res.SuffixTags, res.Resolution)
	}

	res.FallbackCodes = BuildFallbackCodes(res.Number, res.ShortNumber)
	return res
}

func detectPartIndex(cleaned string, hasSub *bool) int {
	if m := rePartCD.FindStringSubmatch(cleaned); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 99 {
			return n
		}
	}
	// Distinguish "-C-C" (part 3 + Chinese sub) from single "-C" (Chinese sub).
	if rePartCC.MatchString(cleaned) {
		*hasSub = true
		return 3
	}
	if m := rePartLetterEnd.FindStringSubmatch(cleaned); len(m) > 1 {
		ch := strings.ToLower(m[1])[0]
		switch ch {
		case 'a':
			return 1
		case 'b':
			return 2
		case 'd':
			return 4
		case 'e':
			return 5
		case 'f':
			return 6
		}
	}
	// Detect trailing numeric part like juvr00294_1_8k or ssis001_2 (avoid matching regular code digits like SSIS-001).
	if m := rePartNumTrail.FindStringSubmatch(cleaned); len(m) > 1 {
		if idx := strings.LastIndex(cleaned, m[0]); idx >= 6 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 9 {
				return n
			}
		}
	}
	return 0
}

func hasExplicitSubTag(s string) bool {
	// Avoid false positives like "xxch" or "beach" by requiring explicit separators around "ch"/"c".
	if reSubTag.MatchString(s) {
		// Ensure "-c" isn't just a letter inside a code prefix like "C-0930"
		m := reSubTag.FindStringSubmatchIndex(s)
		if m != nil && m[0] > 3 {
			return true
		}
		if strings.Contains(s, "中字") || strings.Contains(s, "中文") {
			return true
		}
	}
	return false
}

func extractNumber(s string, res *ParseResult) {
	// 1. FC2
	if m := reFC2.FindStringSubmatch(s); len(m) > 1 {
		res.Number = "FC2-PPV-" + m[1]
		res.ShortNumber = res.Number
		res.Category = "fc2"
		return
	}

	// 2. HeyDouga / Tokyo-Hot / Heyzo / Kin8 / C0930 / H4610
	if m := reHeydouga.FindStringSubmatch(s); len(m) > 2 {
		res.Number = "HEYDOUGA-" + m[1] + "-" + strings.ToUpper(m[2])
		res.ShortNumber = m[1] + "-" + strings.ToUpper(m[2])
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}
	if m := reTokyoHot.FindStringSubmatch(s); len(m) > 1 {
		res.Number = strings.ToUpper(m[1])
		res.ShortNumber = res.Number
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}
	if m := reHeyzo.FindStringSubmatch(s); len(m) > 1 {
		res.Number = "HEYZO-" + m[1]
		res.ShortNumber = res.Number
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}
	if m := reKin8.FindStringSubmatch(s); len(m) > 1 {
		res.Number = "KIN8-" + m[1]
		res.ShortNumber = res.Number
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}
	if m := reC0930H4610.FindStringSubmatch(s); len(m) > 1 {
		res.Number = strings.ToLower(strings.ReplaceAll(m[1], "_", "-"))
		res.ShortNumber = res.Number
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}

	// 3. Uncensored 6-digit date codes (e.g., 123456_999 or 091224-001; protects 091xxx from Chinese 91 misclassification)
	if m := reUncensDate.FindStringSubmatch(s); len(m) > 3 {
		res.Number = m[1] + m[2] + m[3]
		res.ShortNumber = res.Number
		res.Category = "uncensored"
		res.IsUncensored = true
		return
	}

	// 4. Protected alpha-numeric labels like T28-613, S2MBD-012 (must run BEFORE maker-prefix stripper!)
	for _, m := range reAlphaNumLabel.FindAllStringSubmatch(s, -1) {
		lbl := strings.ToUpper(m[1])
		if protectedLabels[lbl] {
			num := trimRedundantLeadingZeros(m[2])
			res.Number = lbl + "-" + num
			res.ShortNumber = res.Number
			res.Category = "censored"
			return
		}
	}

	// Strip YYYY-MM-DD metadata dates before standard code matching (but after checking western date codes if no JAV code exists)
	noDate := reDateMeta.ReplaceAllString(s, " ")

	// 5. Maker numeric prefix (e.g. 200GANA-2348, 300MAAN-783, 136SW-854)
	if m := rePrefixMaker.FindStringSubmatch(noDate); len(m) > 3 {
		makerNum := m[1]
		letters := strings.ToUpper(m[2])
		digits := trimRedundantLeadingZeros(m[3])
		if !noisePrefixes[letters] {
			res.Number = makerNum + letters + "-" + digits
			res.ShortNumber = letters + "-" + digits
			res.Category = "amateur"
			return
		}
	}

	// 6. Standard code (e.g. SSIS-001, ABC-1997, MIDA-00850 -> MIDA-850)
	for _, m := range reStdCode.FindAllStringSubmatch(noDate, -1) {
		prefix := strings.ToUpper(m[1])
		if noisePrefixes[prefix] {
			continue
		}
		digits := trimRedundantLeadingZeros(m[2])
		res.Number = prefix + "-" + digits
		res.ShortNumber = res.Number
		res.Category = "censored"
		return
	}

	// 7. Compact code without hyphen (e.g. ssis00001, juvr00294, t2800586, 118abw00001, 300mium01307)
	if m := regexp.MustCompile(`(?i)\b(t28)0*(\d{3,5})\b`).FindStringSubmatch(noDate); len(m) > 2 {
		res.Number = "T28-" + trimRedundantLeadingZeros(m[2])
		res.ShortNumber = res.Number
		res.Category = "censored"
		return
	}
	for _, m := range reCompactCID.FindAllStringSubmatch(noDate, -1) {
		makerNum := m[1]
		prefix := strings.ToUpper(m[2])
		if noisePrefixes[prefix] {
			continue
		}
		digits := trimRedundantLeadingZeros(m[3])
		res.Number = makerNum + prefix + "-" + digits
		res.ShortNumber = prefix + "-" + digits
		res.Category = "amateur"
		return
	}
	for _, m := range reCompactCode.FindAllStringSubmatch(noDate, -1) {
		prefix := strings.ToUpper(m[1])
		if noisePrefixes[prefix] {
			continue
		}
		digits := trimRedundantLeadingZeros(m[2])
		res.Number = prefix + "-" + digits
		res.ShortNumber = res.Number
		res.Category = "censored"
		return
	}

	// 8. Western date-formatted release (e.g., BrazzersExxtra.2024.05.12)
	if m := reWesternDate.FindStringSubmatch(s); len(m) > 4 {
		yr := m[2]
		if len(yr) == 2 {
			yn, _ := strconv.Atoi(yr)
			if yn >= 70 {
				yr = strconv.Itoa(1900 + yn)
			} else {
				yr = strconv.Itoa(2000 + yn)
			}
		}
		mo, _ := strconv.Atoi(m[3])
		dy, _ := strconv.Atoi(m[4])
		if mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			res.Number = m[1] + "." + yr + "." + pad2(mo) + "." + pad2(dy)
			res.ShortNumber = res.Number
			res.Category = "western"
			return
		}
	}

	res.Category = "unknown"
}

// BuildFallbackCodes generates ordered search candidates (full -> short -> zero-trimmed -> 3-digit zero-padded).
func BuildFallbackCodes(number, shortNumber string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(c string) {
		c = strings.TrimSpace(c)
		if c == "" {
			return
		}
		key := strings.ToUpper(c)
		if !seen[key] {
			seen[key] = true
			out = append(out, c)
		}
	}

	add(number)
	add(shortNumber)

	// Generate zero-padded (3 digits) and unpadded variants for standard PREFIX-NUM codes.
	for _, base := range []string{number, shortNumber} {
		parts := strings.Split(base, "-")
		if len(parts) == 2 && isDigits(parts[1]) {
			n, err := strconv.Atoi(parts[1])
			if err == nil && n > 0 {
				if len(parts[1]) < 3 {
					add(parts[0] + "-" + pad3(n))
				}
				if len(parts[1]) >= 5 {
					add(parts[0] + "-" + strconv.Itoa(n))
					if n < 1000 {
						add(parts[0] + "-" + pad3(n))
					}
				}
				if strings.HasPrefix(parts[1], "0") {
					add(parts[0] + "-" + strconv.Itoa(n))
				}
			}
		}
	}
	return out
}

// NumbersMatch verifies strict number equivalence between queried number and a provider result
// so fuzzy matches like DV-114 vs DV-1141 are rejected.
func NumbersMatch(want, got string) bool {
	nw := canonicalCompareKey(want)
	ng := canonicalCompareKey(got)
	if nw == "" || ng == "" {
		return false
	}
	if nw == ng {
		return true
	}
	// Compare FC2 bare number equivalence: FC2-PPV-1234567 == FC2-1234567
	if strings.HasPrefix(nw, "FC2") && strings.HasPrefix(ng, "FC2") {
		dw := extractDigitsOnly(nw[3:])
		dg := extractDigitsOnly(ng[3:])
		return dw != "" && dw == dg
	}
	// Compare standard PREFIX-NUM ignoring leading zeros (e.g., SSIS-001 == SSIS-00001)
	pw, dw := splitAlphaDigits(nw)
	pg, dg := splitAlphaDigits(ng)
	if pw != "" && dw != "" && pg != "" && dg != "" {
		if strings.TrimLeft(dw, "0") != strings.TrimLeft(dg, "0") {
			return false
		}
		if pw == pg {
			return true
		}
		// Allow maker numeric prefix match: 200GANA == GANA
		if strings.HasSuffix(pw, pg) && isDigits(strings.TrimSuffix(pw, pg)) {
			return true
		}
		if strings.HasSuffix(pg, pw) && isDigits(strings.TrimSuffix(pg, pw)) {
			return true
		}
	}
	return false
}

// ---------- File Classification (Junk / Video / STRM) ----------

type FileClassification struct {
	Kind   string // video | strm | empty_strm | subtitle | image | junk | unknown
	Keep   bool
	Reason string
}

func ClassifyFile(path string, fileSize int64, minVideoSizeMB int, cfg CleanerConfig) FileClassification {
	base := filepath.Base(fsutil.NormalizeNFC(path))
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(base), "."))

	if subExts[ext] {
		return FileClassification{Kind: "subtitle", Keep: true, Reason: "subtitle"}
	}

	// Keyword junk check
	lowerBase := strings.ToLower(base)
	for _, kw := range cfg.JunkKeywords {
		if kw != "" && strings.Contains(lowerBase, strings.ToLower(kw)) {
			return FileClassification{Kind: "junk", Keep: false, Reason: "ad-keyword:" + kw}
		}
	}

	if ext == "strm" {
		raw, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(raw)) == "" {
			return FileClassification{Kind: "empty_strm", Keep: false, Reason: "empty-strm"}
		}
		// STRM files are naturally exempt from minimum video size filter.
		return FileClassification{Kind: "strm", Keep: true, Reason: "strm"}
	}

	if imageExts[ext] {
		return FileClassification{Kind: "image", Keep: true, Reason: "image"}
	}

	for _, jext := range cfg.JunkExtensions {
		if strings.EqualFold(ext, strings.TrimPrefix(jext, ".")) {
			return FileClassification{Kind: "junk", Keep: false, Reason: "junk-ext:" + ext}
		}
	}

	if videoExts[ext] {
		minBytes := int64(minVideoSizeMB) * 1024 * 1024
		if minBytes > 0 && fileSize > 0 && fileSize < minBytes {
			return FileClassification{Kind: "junk", Keep: false, Reason: "video-too-small"}
		}
		return FileClassification{Kind: "video", Keep: true, Reason: "video"}
	}

	return FileClassification{Kind: "unknown", Keep: false, Reason: "unsupported-ext"}
}

func IsVideoOrSTRM(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	return videoExts[ext]
}

// ---------- Metadata Text Sanitizers ----------

// CleanTitle strips duplicate leading number, trailing actor names, CD suffixes,
// and XML control characters while preserving Japanese punctuation like 「」 and ・.
func CleanTitle(title, number string, actors []string) string {
	t := sanitizeXMLText(fsutil.NormalizeNFC(strings.TrimSpace(title)))
	if t == "" {
		return ""
	}
	// Strip duplicate leading number
	if number != "" {
		esc := regexp.QuoteMeta(number)
		reLead := regexp.MustCompile(`(?i)^\s*[\[\(【（]?` + esc + `[\]\)】）]?\s*[-—:：|·]?\s*`)
		t = reLead.ReplaceAllString(t, "")
	}
	// Strip trailing repeated actor names (common on DMM/FANZA)
	for _, a := range actors {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if strings.HasSuffix(t, " "+a) || strings.HasSuffix(t, "　"+a) {
			trimmed := strings.TrimSpace(strings.TrimSuffix(t, a))
			if len([]rune(trimmed)) >= 4 {
				t = trimmed
			}
		}
	}
	// Strip trailing -cd1 / -cd2 from NFO title for Emby compatibility
	t = rePartCD.ReplaceAllString(t, "")
	t = reMultiSpace.ReplaceAllString(t, " ")
	return strings.TrimSpace(t)
}

func CleanActorName(name string) string {
	s := sanitizeXMLText(fsutil.NormalizeNFC(name))
	s = reZeroWidth.ReplaceAllString(s, "")
	s = reActorParens.ReplaceAllString(s, "")
	s = reActorAgeJob.ReplaceAllString(s, "")
	s = reMultiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func CleanActors(actors []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(actors))
	for _, a := range actors {
		c := CleanActorName(a)
		if c == "" || c == "----" || c == "-" {
			continue
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

func CleanDirector(d string) string {
	s := sanitizeXMLText(strings.TrimSpace(d))
	if s == "" || s == "----" || s == "---" || s == "-" || strings.EqualFold(s, "unknown") {
		return ""
	}
	return s
}

func CleanSummary(s string) string {
	s = html.UnescapeString(s)
	s = reHTMLTag.ReplaceAllString(s, "")
	s = sanitizeXMLText(fsutil.NormalizeNFC(s))
	lines := strings.Split(s, "\n")
	var cleanLines []string
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			cleanLines = append(cleanLines, ln)
		}
	}
	return strings.Join(cleanLines, "\n")
}

// SanitizeXMLText removes illegal XML 1.0 control characters (e.g., U+0002).
func sanitizeXMLText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

// ---------- Path Template Renderer ----------

// NumberInitialLetter returns the A-Z uppercase initial of a canonical number,
// "0-9" for digit-leading numbers (e.g. 300MIUM-1307, 032517-505), or "#" otherwise.
func NumberInitialLetter(number string) string {
	s := strings.ToUpper(strings.TrimSpace(number))
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
		if r >= '0' && r <= '9' {
			return "0-9"
		}
		break
	}
	return "#"
}

// NumberAlphaLetter returns the first ASCII letter A-Z anywhere in a number (e.g. 300MIUM-1307 -> "M"),
// falling back to "0-9" when the number contains no letters.
func NumberAlphaLetter(number string) string {
	s := strings.ToUpper(strings.TrimSpace(number))
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
	}
	return "0-9"
}

// RenderTemplatePath renders slash-separated templates like "{letter}/{number}/{number}",
// automatically collapsing empty variable segments and safely truncating segments > 220 bytes
// while preserving number/suffix/part markers.
func RenderTemplatePath(tmpl string, vars map[string]string, suffix string, partIndex int) (relDir string, fileStem string) {
	if strings.TrimSpace(tmpl) == "" {
		tmpl = "{first_actor}/{number}/{number}"
	}
	rawSegs := strings.Split(strings.ReplaceAll(tmpl, "\\", "/"), "/")
	rendered := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		r := renderSingleSegment(seg, vars)
		if r == "" {
			continue // Automatically collapse empty variable segments!
		}
		rendered = append(rendered, r)
	}

	if len(rendered) == 0 {
		fallback := sanitizePathSegment(vars["number"])
		if fallback == "" {
			fallback = "UNKNOWN"
		}
		rendered = []string{fallback}
	}

	fileStem = rendered[len(rendered)-1]
	if suffix != "" && !strings.Contains(strings.ToUpper(fileStem), strings.ToUpper(suffix)) {
		fileStem += suffix
	}
	if partIndex > 0 {
		fileStem += "-cd" + strconv.Itoa(partIndex)
	}
	fileStem = truncateSegmentSafe(fileStem, vars["number"], suffix, partIndex, 210)

	if len(rendered) > 1 {
		dirs := make([]string, 0, len(rendered)-1)
		for _, d := range rendered[:len(rendered)-1] {
			dirs = append(dirs, truncateSegmentSafe(d, vars["number"], "", 0, 210))
		}
		relDir = filepath.Join(dirs...)
	}
	return relDir, fileStem
}

var reTemplateVar = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

func renderSingleSegment(seg string, vars map[string]string) string {
	matches := reTemplateVar.FindAllStringSubmatch(seg, -1)
	if len(matches) == 0 {
		return sanitizePathSegment(seg)
	}
	anyFilled := false
	out := reTemplateVar.ReplaceAllStringFunc(seg, func(token string) string {
		key := token[1 : len(token)-1]
		val := strings.TrimSpace(vars[key])
		if val != "" {
			anyFilled = true
		}
		return val
	})
	if !anyFilled {
		return ""
	}
	// Clean orphaned leading/trailing separators left by optional variables.
	out = strings.Trim(out, " -_.")
	return sanitizePathSegment(out)
}

func sanitizePathSegment(s string) string {
	s = fsutil.NormalizeNFC(s)
	s = reZeroWidth.ReplaceAllString(s, "")
	s = reInvalidChars.ReplaceAllString(s, " ")
	s = reMultiSpace.ReplaceAllString(s, " ")
	s = strings.Trim(s, " .")
	return s
}

func truncateSegmentSafe(seg, number, suffix string, partIndex, maxBytes int) string {
	if len(seg) <= maxBytes {
		return seg
	}
	tail := ""
	if suffix != "" {
		tail += suffix
	}
	if partIndex > 0 {
		tail += "-cd" + strconv.Itoa(partIndex)
	}
	head := seg
	if tail != "" && strings.HasSuffix(head, tail) {
		head = strings.TrimSuffix(head, tail)
	}
	budget := maxBytes - len(tail)
	if budget < 16 {
		budget = 16
	}
	var b strings.Builder
	for _, r := range head {
		if b.Len()+len(string(r)) > budget {
			break
		}
		b.WriteRune(r)
	}
	res := strings.TrimRight(b.String(), " -_.") + tail
	if res == "" && number != "" {
		return number + tail
	}
	return res
}

// ---------- Helpers ----------

func normalizeResolution(r string) string {
	u := strings.ToUpper(strings.TrimSpace(r))
	switch u {
	case "2160P":
		return "4K"
	case "8K", "4K", "1440P", "1080P", "720P", "480P":
		return u
	default:
		return u
	}
}

func trimRedundantLeadingZeros(digits string) string {
	if len(digits) >= 5 {
		t := strings.TrimLeft(digits, "0")
		if len(t) < 3 {
			return pad3Str(t)
		}
		return t
	}
	return digits
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func pad3(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}

func pad3Str(s string) string {
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func canonicalCompareKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func extractDigitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimLeft(b.String(), "0")
}

func splitAlphaDigits(s string) (string, string) {
	i := len(s)
	for i > 0 && unicode.IsDigit(rune(s[i-1])) {
		i--
	}
	if i == 0 || i == len(s) {
		return "", ""
	}
	return s[:i], s[i:]
}

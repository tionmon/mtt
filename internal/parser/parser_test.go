package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePathEdgeCases(t *testing.T) {
	cfg := DefaultCleanerConfig()
	cases := []struct {
		name       string
		path       string
		wantNum    string
		wantShort  string
		wantPart   int
		wantSub    bool
		wantUncens bool
		wantExtra  bool
		wantRes    string
	}{
		{
			name:    "psoriasis website prefix and resolution",
			path:    "/dl/[hhd800.com]@SSIS-001-4K60FPS.mp4",
			wantNum: "SSIS-001", wantShort: "SSIS-001", wantRes: "4K",
		},
		{
			name:    "forum prefix and chinese sub",
			path:    "/dl/[ThZu.Cc]sis001.com-MIDA-00850-C.mkv",
			wantNum: "MIDA-850", wantShort: "MIDA-850", wantSub: true,
		},
		{
			name:    "protected T28 label",
			path:    "/dl/t2800586.mp4",
			wantNum: "T28-586", wantShort: "T28-586",
		},
		{
			name:    "protected T28 hyphen",
			path:    "/dl/T28-613.mp4",
			wantNum: "T28-613", wantShort: "T28-613",
		},
		{
			name:    "amateur maker numeric prefix",
			path:    "/dl/200GANA-2348_1080p.mp4",
			wantNum: "200GANA-2348", wantShort: "GANA-2348", wantRes: "1080P",
		},
		{
			name:    "year-like 1997 number preserved",
			path:    "/dl/ABP-1997.mp4",
			wantNum: "ABP-1997", wantShort: "ABP-1997",
		},
		{
			name:       "uncensored 091 date not misclassified as 91",
			path:       "/dl/091224_001.mp4",
			wantNum:    "091224_001", wantShort: "091224_001", wantUncens: true, wantPart: 0,
		},
		{
			name:       "H264 codec not misclassified as part",
			path:       "/dl/PRED-456.H.264.1080p.mp4",
			wantNum:    "PRED-456", wantShort: "PRED-456", wantPart: 0, wantRes: "1080P",
		},
		{
			name:     "cd10 multipart",
			path:     "/dl/IPX-123-cd10.mp4",
			wantNum:  "IPX-123", wantShort: "IPX-123", wantPart: 10,
		},
		{
			name:     "part C plus sub -C-C",
			path:     "/dl/SONE-100-C-C.mp4",
			wantNum:  "SONE-100", wantShort: "SONE-100", wantPart: 3, wantSub: true,
		},
		{
			name:       "UC combo tag",
			path:       "/dl/MIDV-321_UC.mp4",
			wantNum:    "MIDV-321", wantShort: "MIDV-321", wantSub: true, wantUncens: true,
		},
		{
			name:      "FC2 with SP extra",
			path:      "/dl/FC2-PPV-3456789-SP.mp4",
			wantNum:   "FC2-PPV-3456789", wantShort: "FC2-PPV-3456789", wantExtra: true,
		},
		{
			name:    "parent folder Chinese sub fallback",
			path:    "/dl/中文字幕/STARS-888.mp4",
			wantNum: "STARS-888", wantShort: "STARS-888", wantSub: true,
		},
		{
			name:    "xxch word not misclassified as sub",
			path:    "/dl/beach-ABC-123.mp4",
			wantNum: "ABC-123", wantShort: "ABC-123", wantSub: false,
		},
		{
			name:     "real emby strm 4k2.me@juvr00294_1_8k",
			path:     "/media/Winlog/imtt/juvr-294/4k2.me@juvr00294_1_8k.strm",
			wantNum:  "JUVR-294", wantShort: "JUVR-294", wantPart: 1, wantRes: "8K",
		},
		{
			name:     "real emby strm 4k2.me@juvr00294_2_8k",
			path:     "/media/Winlog/imtt/juvr-294/4k2.me@juvr00294_2_8k.strm",
			wantNum:  "JUVR-294", wantShort: "JUVR-294", wantPart: 2, wantRes: "8K",
		},
		{
			name:    "real emby strm 4k688.com@300MIUM-1307",
			path:    "/media/Winlog/imtt/300MIUM-1307/4k688.com@300MIUM-1307.strm",
			wantNum: "300MIUM-1307", wantShort: "MIUM-1307",
		},
		{
			name:    "compact FANZA maker prefix CID 118abw00001",
			path:    "/dl/118abw00001.mp4",
			wantNum: "118ABW-001", wantShort: "ABW-001",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParsePath(tc.path, cfg)
			if got.Number != tc.wantNum {
				t.Errorf("Number = %q, want %q (cleaned=%q)", got.Number, tc.wantNum, got.CleanedName)
			}
			if got.ShortNumber != tc.wantShort {
				t.Errorf("ShortNumber = %q, want %q", got.ShortNumber, tc.wantShort)
			}
			if got.PartIndex != tc.wantPart {
				t.Errorf("PartIndex = %d, want %d", got.PartIndex, tc.wantPart)
			}
			if got.HasChineseSub != tc.wantSub {
				t.Errorf("HasChineseSub = %v, want %v", got.HasChineseSub, tc.wantSub)
			}
			if got.IsUncensored != tc.wantUncens {
				t.Errorf("IsUncensored = %v, want %v", got.IsUncensored, tc.wantUncens)
			}
			if got.IsExtra != tc.wantExtra {
				t.Errorf("IsExtra = %v, want %v", got.IsExtra, tc.wantExtra)
			}
			if tc.wantRes != "" && got.Resolution != tc.wantRes {
				t.Errorf("Resolution = %q, want %q", got.Resolution, tc.wantRes)
			}
		})
	}
}

func TestNumbersMatchAndTemplateFolding(t *testing.T) {
	if !NumbersMatch("SSIS-001", "SSIS-00001") {
		t.Fatal("expected SSIS-001 == SSIS-00001")
	}
	if !NumbersMatch("200GANA-2348", "GANA-2348") {
		t.Fatal("expected 200GANA-2348 == GANA-2348")
	}
	if NumbersMatch("DV-114", "DV-1141") {
		t.Fatal("DV-114 must NOT match DV-1141")
	}

	// Empty series segment must collapse cleanly
	relDir, stem := RenderTemplatePath("{maker}/{series}/{number}/{number}", map[string]string{
		"maker":  "S1",
		"series": "",
		"number": "SSIS-001",
	}, "-C", 2)
	wantDir := filepath.Join("S1", "SSIS-001")
	if relDir != wantDir || stem != "SSIS-001-C-cd2" {
		t.Fatalf("got relDir=%q stem=%q, want %q / SSIS-001-C-cd2", relDir, stem, wantDir)
	}

	// Initial letter template {letter}/{number}/{number}
	if got := NumberInitialLetter("SONE-400"); got != "S" {
		t.Fatalf("NumberInitialLetter(SONE-400) = %q, want S", got)
	}
	if got := NumberInitialLetter("300MIUM-1307"); got != "0-9" {
		t.Fatalf("NumberInitialLetter(300MIUM-1307) = %q, want 0-9", got)
	}
	if got := NumberAlphaLetter("300MIUM-1307"); got != "M" {
		t.Fatalf("NumberAlphaLetter(300MIUM-1307) = %q, want M", got)
	}
	lDir, lStem := RenderTemplatePath("{letter}/{number}/{number}", map[string]string{
		"letter": NumberInitialLetter("SONE-400"),
		"number": "SONE-400",
	}, "", 0)
	if lDir != filepath.Join("S", "SONE-400") || lStem != "SONE-400" {
		t.Fatalf("got %q / %q, want S/SONE-400 / SONE-400", lDir, lStem)
	}

	// STRM exempt from min size, empty STRM rejected
	tmp := t.TempDir()
	okStrm := filepath.Join(tmp, "SSIS-001.strm")
	_ = os.WriteFile(okStrm, []byte("http://example.com/v.mp4\n"), 0o644)
	if c := ClassifyFile(okStrm, 25, 150, DefaultCleanerConfig()); c.Kind != "strm" || !c.Keep {
		t.Fatalf("valid strm rejected: %+v", c)
	}
	emptyStrm := filepath.Join(tmp, "SSIS-002.strm")
	_ = os.WriteFile(emptyStrm, []byte("   \n"), 0o644)
	if c := ClassifyFile(emptyStrm, 4, 150, DefaultCleanerConfig()); c.Kind != "empty_strm" || c.Keep {
		t.Fatalf("empty strm not intercepted: %+v", c)
	}

	// CleanTitle preserves Japanese punctuation and strips duplicate number & trailing actor
	cleaned := CleanTitle("SSIS-001 「禁欲」・3日間 葵つかさ", "SSIS-001", []string{"葵つかさ"})
	if !strings.Contains(cleaned, "「禁欲」・3日間") || strings.Contains(cleaned, "SSIS-001") || strings.Contains(cleaned, "葵つかさ") {
		t.Fatalf("CleanTitle unexpected: %q", cleaned)
	}
}

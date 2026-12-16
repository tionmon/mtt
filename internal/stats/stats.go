package stats

import (
	"sort"
	"strings"
	"time"

	"github.com/mtt-project/mtt/internal/db"
)

type RankItem struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type DayTrend struct {
	Day     string `json:"day"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
}

type Overview struct {
	TotalMedia        int        `json:"total_media"`
	TotalSizeBytes    int64      `json:"total_size_bytes"`
	TotalLibraries    int        `json:"total_libraries"`
	SubEmbeddedCount  int        `json:"sub_embedded_count"`
	SubExternalCount  int        `json:"sub_external_count"`
	SubNoneCount      int        `json:"sub_none_count"`
	SubCoveragePct    float64    `json:"sub_coverage_pct"`
	StillsCoveragePct float64    `json:"stills_coverage_pct"`
	TrailerCovPct     float64    `json:"trailer_coverage_pct"`
	FourKCount        int        `json:"four_k_count"`
	UncensoredCount   int        `json:"uncensored_count"`
	TasksPending      int        `json:"tasks_pending"`
	TasksRunning      int        `json:"tasks_running"`
	TasksSuccess      int        `json:"tasks_success"`
	TasksFailed       int        `json:"tasks_failed"`
	TasksSkipped      int        `json:"tasks_skipped"`
	TrashCount        int        `json:"trash_count"`
	OpenAuditIssues   int        `json:"open_audit_issues"`
	TranslationCached int64      `json:"translation_cached"`
	TopActors         []RankItem `json:"top_actors"`
	TopMakers         []RankItem `json:"top_makers"`
	TopSeries         []RankItem `json:"top_series"`
	ProviderHits      []RankItem `json:"provider_hits"`
	Trend30d          []DayTrend `json:"trend_30d"`
}

func Compute(store *db.Store) (*Overview, error) {
	ov := &Overview{}

	libs, _ := store.ListLibraries()
	ov.TotalLibraries = len(libs)
	ov.TranslationCached = store.CountTranslationCache()

	if trashItems, err := store.ListTrashRecords(false); err == nil {
		ov.TrashCount = len(trashItems)
	}
	if issues, err := store.ListAuditIssues("open"); err == nil {
		ov.OpenAuditIssues = len(issues)
	}

	// Media stats
	actorCounts := map[string]int{}
	makerCounts := map[string]int{}
	seriesCounts := map[string]int{}
	provCounts := map[string]int{}
	withStills := 0
	withTrailer := 0

	page := 1
	for {
		items, total, err := store.ListMediaItems(db.MediaFilter{Page: page, PageSize: 200})
		if err != nil {
			return nil, err
		}
		ov.TotalMedia = total
		for _, m := range items {
			ov.TotalSizeBytes += m.FileSize
			switch m.SubKind {
			case "embedded", "both":
				ov.SubEmbeddedCount++
			case "external":
				ov.SubExternalCount++
			default:
				ov.SubNoneCount++
			}
			if m.StillCount > 0 {
				withStills++
			}
			if m.HasTrailer {
				withTrailer++
			}
			res := strings.ToUpper(m.Resolution)
			if res == "4K" || res == "2160P" || res == "8K" {
				ov.FourKCount++
			}
			if m.IsUncensored {
				ov.UncensoredCount++
			}
			for _, a := range m.Actors {
				if strings.TrimSpace(a) != "" {
					actorCounts[a]++
				}
			}
			if strings.TrimSpace(m.Maker) != "" {
				makerCounts[m.Maker]++
			}
			if strings.TrimSpace(m.Series) != "" {
				seriesCounts[m.Series]++
			}
			if strings.TrimSpace(m.Provider) != "" {
				provCounts[m.Provider]++
			}
		}
		if len(items) < 200 || page*200 >= total {
			break
		}
		page++
	}

	if ov.TotalMedia > 0 {
		ov.SubCoveragePct = float64(ov.SubEmbeddedCount+ov.SubExternalCount) * 100 / float64(ov.TotalMedia)
		ov.StillsCoveragePct = float64(withStills) * 100 / float64(ov.TotalMedia)
		ov.TrailerCovPct = float64(withTrailer) * 100 / float64(ov.TotalMedia)
	}

	ov.TopActors = topN(actorCounts, 10)
	ov.TopMakers = topN(makerCounts, 10)
	ov.TopSeries = topN(seriesCounts, 10)
	ov.ProviderHits = topN(provCounts, 12)

	// Task counts & 30-day trend
	dayMap := map[string]*DayTrend{}
	today := time.Now()
	for i := 29; i >= 0; i-- {
		d := today.AddDate(0, 0, -i).Format("2006-01-02")
		dayMap[d] = &DayTrend{Day: d}
	}

	tasks, _, _ := store.ListTasks(db.TaskFilter{Page: 1, PageSize: 200})
	for _, t := range tasks {
		switch t.Status {
		case "pending":
			ov.TasksPending++
		case "running":
			ov.TasksRunning++
		case "success", "translation_failed":
			ov.TasksSuccess++
		case "failed", "interrupted":
			ov.TasksFailed++
		case "skipped":
			ov.TasksSkipped++
		}
		d := t.CreatedAt.Format("2006-01-02")
		if slot, ok := dayMap[d]; ok {
			if t.Status == "success" || t.Status == "translation_failed" {
				slot.Success++
			} else if t.Status == "failed" {
				slot.Failed++
			}
		}
	}

	for i := 29; i >= 0; i-- {
		d := today.AddDate(0, 0, -i).Format("2006-01-02")
		ov.Trend30d = append(ov.Trend30d, *dayMap[d])
	}

	return ov, nil
}

func topN(m map[string]int, limit int) []RankItem {
	out := make([]RankItem, 0, len(m))
	for k, v := range m {
		out = append(out, RankItem{Name: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

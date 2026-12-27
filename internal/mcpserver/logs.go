package mcpserver

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/service/logs"
)

func (s *session) addLogTools() {
	groups := make([]any, len(logs.GroupFields))
	for i, f := range logs.GroupFields {
		groups[i] = f
	}
	add(s, tool{
		name: "search_logs", title: "Search website logs", needs: []string{scopeLogsRead},
		about: "Search or count nginx log entries of one website, newest first. group_by answers \"which pages fail\" or \"who sends the most requests\" without reading lines.",
		enums: map[string][]any{"log": {"access", "error"}, "group_by": groups},
	}, s.searchLogs)
	add(s, tool{
		name: "traffic_summary", title: "Traffic and errors per website", needs: []string{scopeMetricsRead},
		about: "Requests, 4xx, 5xx, and bytes per website over a period. Use sort_by=errors for the website with the most errors.",
		enums: map[string][]any{"range": {"1h", "6h", "24h", "7d"}, "sort_by": {"errors", "requests", "bytes"}},
	}, s.trafficSummary)
}

type searchLogsInput struct {
	Site     string `json:"site" jsonschema:"domain, alias, or config file name; default for requests that match no website"`
	Log      string `json:"log,omitempty" jsonschema:"access by default"`
	Status   string `json:"status,omitempty" jsonschema:"code or family, such as 502 or 5xx"`
	Contains string `json:"contains,omitempty" jsonschema:"text the line must contain, any case"`
	Since    string `json:"since,omitempty" jsonschema:"how far back, such as 30m, 6h, or 7d; everything kept by default"`
	GroupBy  string `json:"group_by,omitempty" jsonschema:"count per value instead of listing entries"`
	Limit    int    `json:"limit,omitempty" jsonschema:"20 by default, 100 at most"`
}

func parseSince(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(v, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return time.Now().AddDate(0, 0, -n), nil
		}
	} else if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return time.Now().Add(-d), nil
	}
	return time.Time{}, invalid("since must be a duration such as 30m, 6h, or 7d")
}

func (s *session) searchLogs(ctx context.Context, in searchLogsInput) (reply, error) {
	since, err := parseSince(in.Since)
	if err != nil {
		return reply{}, err
	}
	domain := "default"
	if in.Site != "default" {
		st, err := s.Sites.Find(ctx, in.Site)
		if err != nil {
			return reply{}, err
		}
		domain = st.Domain
	}
	res, err := s.Logs.Search(ctx, logs.SearchInput{
		Domain: domain, Type: in.Log, Status: in.Status, Contains: in.Contains, Since: since, GroupBy: in.GroupBy, Limit: min(in.Limit, 100),
	})
	if err != nil {
		return reply{}, err
	}
	doc := struct {
		Note    string       `json:"note"`
		File    string       `json:"file"`
		From    *time.Time   `json:"from,omitempty"`
		Scanned int          `json:"lines_read"`
		Partial bool         `json:"older_lines_not_read,omitempty"`
		Matched int          `json:"matched"`
		Groups  []logs.Group `json:"groups,omitempty"`
		Entries []logs.Entry `json:"entries,omitempty"`
	}{untrusted, res.Path, res.From, res.Scanned, res.Partial, res.Matched, res.Groups, res.Entries}
	return reply{data: doc}, nil
}

type trafficInput struct {
	Range  string `json:"range,omitempty" jsonschema:"24h by default"`
	SortBy string `json:"sort_by,omitempty" jsonschema:"requests by default"`
	Limit  int    `json:"limit,omitempty" jsonschema:"10 by default, 100 at most"`
}

func (s *session) trafficSummary(ctx context.Context, in trafficInput) (reply, error) {
	in.Range = orElse(in.Range, "24h")
	totals, err := s.Metrics.SiteTotals(ctx, in.Range)
	if err != nil {
		return reply{}, err
	}
	type trafficRow struct {
		Site     string  `json:"site"`
		Requests int     `json:"requests"`
		S5xx     int     `json:"errors_5xx"`
		S4xx     int     `json:"errors_4xx"`
		Percent  float64 `json:"percent_5xx"`
		Bytes    int     `json:"bytes"`
	}
	rows := make([]trafficRow, len(totals))
	sum := trafficRow{Site: "all"}
	for i, t := range totals {
		rows[i] = trafficRow{Site: t.Site, Requests: t.Requests, S5xx: t.S5xx, S4xx: t.S4xx, Bytes: t.Bytes}
		sum.Requests, sum.S5xx, sum.S4xx, sum.Bytes = sum.Requests+t.Requests, sum.S5xx+t.S5xx, sum.S4xx+t.S4xx, sum.Bytes+t.Bytes
	}
	for _, r := range append([]*trafficRow{&sum}, pointers(rows)...) {
		if r.Requests > 0 {
			r.Percent = math.Round(float64(r.S5xx)*1000/float64(r.Requests)) / 10
		}
	}
	slices.SortStableFunc(rows, func(a, b trafficRow) int {
		switch in.SortBy {
		case "errors":
			return cmp.Or(cmp.Compare(b.S5xx, a.S5xx), cmp.Compare(b.S4xx, a.S4xx))
		case "bytes":
			return cmp.Compare(b.Bytes, a.Bytes)
		}
		return cmp.Compare(b.Requests, a.Requests)
	})
	_, to := page(0, in.Limit, len(rows), 10, 100)
	return reply{data: struct {
		Range string       `json:"range"`
		Note  string       `json:"note"`
		Total trafficRow   `json:"total"`
		Count int          `json:"sites_with_traffic"`
		Sites []trafficRow `json:"sites"`
	}{in.Range, "counted every 5 minutes, so the last few minutes may be missing", sum, len(rows), rows[:to]}}, nil
}

func pointers[T any](s []T) []*T {
	out := make([]*T, len(s))
	for i := range s {
		out[i] = &s[i]
	}
	return out
}

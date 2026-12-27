package mcpserver

import (
	"context"
	"time"

	"github.com/jahrulnr/gosite/internal/observability/grafanalite"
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

func (s *session) searchLogs(ctx context.Context, in searchLogsInput) (reply, error) {
	since, err := logs.ParseSince(in.Since)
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
	all, sites, err := s.Metrics.Ranking(ctx, in.Range, in.SortBy)
	if err != nil {
		return reply{}, err
	}
	_, to := page(0, in.Limit, len(sites), 10, 100)
	return reply{data: struct {
		Range string                    `json:"range"`
		Note  string                    `json:"note"`
		Total grafanalite.SiteTraffic   `json:"total"`
		Count int                       `json:"sites_with_traffic"`
		Sites []grafanalite.SiteTraffic `json:"sites"`
	}{in.Range, "counted every 5 minutes, so the last few minutes may be missing", all, len(sites), sites[:to]}}, nil
}

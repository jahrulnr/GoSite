package logs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/pkg/apperror"
)

// scanBytes is how much of the end of a log file a search reads.
const scanBytes = 8 << 20

// GroupFields are the fields SearchInput.GroupBy accepts.
var GroupFields = []string{"status", "path", "client", "agent", "message"}

// SearchInput selects entries from the end of one site's log.
type SearchInput struct {
	Domain string
	// Type is access or error.
	Type string
	// Status is a code such as 502 or a family such as 5xx. Access log only.
	Status string
	// Contains is matched against the raw line, ignoring case.
	Contains string
	Since    time.Time
	// GroupBy counts entries per value instead of listing them.
	GroupBy string
	Limit   int
}

// Entry is one log line, taken apart when its format is known.
type Entry struct {
	Time   *time.Time `json:"time,omitempty"`
	Client string     `json:"client,omitempty"`
	Method string     `json:"method,omitempty"`
	Path   string     `json:"path,omitempty"`
	Status int        `json:"status,omitempty"`
	Millis int        `json:"ms,omitempty"`
	Agent  string     `json:"agent,omitempty"`
	// Message is the text of an error log line, or a line in an unknown format.
	Message string `json:"message,omitempty"`
}

// Group is a count of entries that share a value.
type Group struct {
	Value string     `json:"value"`
	Count int        `json:"count"`
	Last  *time.Time `json:"last,omitempty"`
}

// SearchResult holds the newest matches first.
type SearchResult struct {
	Path string
	// Scanned is the number of lines read, starting at From.
	Scanned int
	From    *time.Time
	// Partial is true when the file is larger than what was read.
	Partial bool
	Matched int
	Entries []Entry
	Groups  []Group
}

// Search filters the end of a site's log.
func (s *Service) Search(ctx context.Context, in SearchInput) (SearchResult, error) {
	kind, err := normalizeLogType(in.Type)
	if err != nil {
		return SearchResult{}, err
	}
	if in.Status != "" && (kind != "access" || !validStatus(in.Status)) {
		return SearchResult{}, apperror.New(apperror.CodeInvalidInput, "status must be a code such as 502 or a family such as 5xx, and only the access log has one")
	}
	if in.GroupBy != "" && !slices.Contains(GroupFields, in.GroupBy) {
		return SearchResult{}, apperror.New(apperror.CodeInvalidInput, "group_by must be one of "+strings.Join(GroupFields, ", "))
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	res := SearchResult{Path: s.siteLogPath(ctx, strings.TrimSpace(in.Domain), kind)}
	data, partial, err := s.readEnd(res.Path)
	if err != nil {
		return SearchResult{}, err
	}
	res.Partial = partial

	contains := strings.ToLower(in.Contains)
	groups := map[string]*Group{}
	lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := string(lines[i])
		if line == "" {
			continue
		}
		e := parseLine(kind, line)
		if !in.Since.IsZero() && e.Time != nil && e.Time.Before(in.Since) {
			break
		}
		res.Scanned++
		if e.Time != nil {
			res.From = e.Time
		}
		if !matchStatus(e.Status, in.Status) || contains != "" && !strings.Contains(strings.ToLower(line), contains) {
			continue
		}
		res.Matched++
		if in.GroupBy == "" {
			if len(res.Entries) < in.Limit {
				res.Entries = append(res.Entries, e)
			}
			continue
		}
		value := e.field(in.GroupBy)
		g := groups[value]
		if g == nil {
			g = &Group{Value: value, Last: e.Time}
			groups[value] = g
		}
		g.Count++
	}
	for _, g := range groups {
		res.Groups = append(res.Groups, *g)
	}
	sort.Slice(res.Groups, func(i, j int) bool {
		a, b := res.Groups[i], res.Groups[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Value < b.Value
	})
	if len(res.Groups) > in.Limit {
		res.Groups = res.Groups[:in.Limit]
	}
	return res, nil
}

// readEnd returns the last scanBytes of a file, starting at a whole line.
func (s *Service) readEnd(path string) (data []byte, partial bool, err error) {
	f, err := s.openFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, apperror.New(apperror.CodeNotFound, "there is no log file "+path+" yet")
	}
	if err != nil {
		return nil, false, apperror.Wrap(apperror.CodeInternal, "open log file failed", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, apperror.Wrap(apperror.CodeInternal, "read log file failed", err)
	}
	// A log may be a pipe or a device, such as /dev/stdout, which never ends.
	if !info.Mode().IsRegular() {
		return nil, false, apperror.New(apperror.CodeInvalidInput, path+" is not a regular file, so it cannot be searched")
	}
	start := info.Size() - scanBytes
	partial = start > 0
	if !partial {
		start = 0
	}
	data, err = io.ReadAll(io.NewSectionReader(f, start, scanBytes))
	if err != nil {
		return nil, false, apperror.Wrap(apperror.CodeInternal, "read log file failed", err)
	}
	if partial {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return data, partial, nil
}

func validStatus(s string) bool {
	if len(s) != 3 || s[0] < '1' || s[0] > '5' {
		return false
	}
	if strings.EqualFold(s[1:], "xx") {
		return true
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

func matchStatus(code int, want string) bool {
	if want == "" {
		return true
	}
	if strings.EqualFold(want[1:], "xx") {
		return code/100 == int(want[0]-'0')
	}
	return strconv.Itoa(code) == want
}

func (e Entry) field(name string) string {
	switch name {
	case "status":
		return strconv.Itoa(e.Status)
	case "path":
		return e.Path
	case "client":
		return e.Client
	case "agent":
		return e.Agent
	default:
		return e.Message
	}
}

var (
	pairPattern     = regexp.MustCompile(`(\w+)="((?:[^"\\]|\\.)*)"`)
	combinedPattern = regexp.MustCompile(`^(\S+) \S+ \S+ \[([^\]]+)\] "(\S+) (\S+)[^"]*" (\d{3}) \S+(?: "[^"]*" "([^"]*)")?`)
	errorPattern    = regexp.MustCompile(`^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) \[(\w+)\] \d+#\d+: (?:\*\d+ )?(.*)$`)
	errorField      = regexp.MustCompile(`, (client|server|request|upstream|host|referrer): `)
)

const nginxTime = "02/Jan/2006:15:04:05 -0700"

func parseLine(kind, line string) Entry {
	if kind == "error" {
		m := errorPattern.FindStringSubmatch(line)
		if m == nil {
			return Entry{Message: line}
		}
		e := Entry{Message: m[3]}
		if t, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local); err == nil {
			e.Time = &t
		}
		// The fields nginx appends say who asked for what. The text before
		// them is the same for every request, so it can be counted.
		if at := errorField.FindStringIndex(m[3]); at != nil {
			e.Message = m[3][:at[0]]
			rest := m[3][at[0]:]
			if _, v, ok := strings.Cut(rest, ", client: "); ok {
				e.Client, _, _ = strings.Cut(v, ",")
			}
			if _, v, ok := strings.Cut(rest, `, request: "`); ok {
				v, _, _ = strings.Cut(v, `"`)
				if f := strings.Fields(v); len(f) > 1 {
					e.Method = f[0]
					e.Path, _, _ = strings.Cut(f[1], "?")
				}
			}
			if _, v, ok := strings.Cut(rest, `, upstream: "`); ok {
				v, _, _ = strings.Cut(v, `"`)
				// Without the page, or every page would be its own message.
				if i := strings.Index(v, "://"); i >= 0 {
					if j := strings.IndexByte(v[i+3:], '/'); j >= 0 {
						v = v[:i+3+j]
					}
				}
				e.Message += ", upstream " + v
			}
		}
		return e
	}
	if m := combinedPattern.FindStringSubmatch(line); m != nil {
		e := Entry{Client: m[1], Method: m[3], Agent: m[6]}
		e.Path, _, _ = strings.Cut(m[4], "?")
		e.Status, _ = strconv.Atoi(m[5])
		if t, err := time.Parse(nginxTime, m[2]); err == nil {
			e.Time = &t
		}
		return e
	}
	pairs := pairPattern.FindAllStringSubmatch(line, -1)
	e := Entry{}
	for _, p := range pairs {
		switch v := p[2]; p[1] {
		case "src", "remote_addr":
			e.Client = v
		case "http_method", "request_method":
			e.Method = v
		case "uri_path", "uri":
			e.Path = v
		case "status":
			e.Status, _ = strconv.Atoi(v)
		case "http_user_agent":
			if v != "-" {
				e.Agent = v
			}
		case "request_time":
			if sec, err := strconv.ParseFloat(v, 64); err == nil {
				e.Millis = int(sec * 1000)
			}
		case "time_local":
			if t, err := time.Parse(nginxTime, v); err == nil {
				e.Time = &t
			}
		}
	}
	if e.Status == 0 {
		return Entry{Time: e.Time, Message: line}
	}
	return e
}

// ParseSince turns a duration such as 30m, 6h, or 7d into a point in time.
// Empty means no limit.
func ParseSince(v string) (time.Time, error) {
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
	return time.Time{}, apperror.New(apperror.CodeInvalidInput, "since must be a duration such as 30m, 6h, or 7d")
}

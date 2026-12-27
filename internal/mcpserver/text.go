package mcpserver

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	redacted = "[redacted]"
	// maxText bounds one block of config, diff, or log text.
	maxText = 24 << 10
	// maxLine bounds one line, because a request can hold kilobytes.
	maxLine = 500
)

var (
	ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|.)`)

	pemPattern     = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)
	prefixPattern  = regexp.MustCompile(`\b(?:gs_pat_|gh[pousr]_|github_pat_|glpat-|sk-|sk_live_|rk_live_|xox[abprs]-|AKIA|ASIA|AIza|npm_|hf_)[A-Za-z0-9_-]{12,}`)
	jwtPattern     = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)?`)
	userinfo       = regexp.MustCompile(`(://[^/\s:@"']*:)[^/\s@"']+@`)
	bearerPattern  = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+|%20)([A-Za-z0-9._~+/=-]{6,})`)
	secretName     = `[\w.-]*(?:passw(?:or)?d|passphrase|pwd|secret|token|credential|signature|api[_-]?key|access[_-]?key|private[_-]?key|auth[_-]?key)[\w.-]*`
	secretPair     = regexp.MustCompile(`(?i)(` + secretName + `)(\\?["']?\s*(?:=|:|%3D)\s*(?:\\["'])?)("[^"\n]*"|'[^'\n]*'|[^\s;,&"'\\})\]]+)`)
	secretOption   = regexp.MustCompile(`(?i)(--?` + secretName + `\s+)("[^"\n]*"|'[^'\n]*'|[^\s;,&"']+)`)
	secretHeader   = regexp.MustCompile(`(?i)((?:proxy_set_header|proxy_pass_header|add_header|fastcgi_param|uwsgi_param|grpc_set_header)\s+\S*(?:auth|token|secret|key|password|cookie)\S*\s+)("[^"\n]*"|'[^'\n]*'|[^\s;]+)`)
	cookiePattern  = regexp.MustCompile(`(?i)\b((?:set-)?cookie:\s*)[^\n"]+`)
	mysqlPassword  = regexp.MustCompile(`(\b(?:mysql\w*|mariadb\S*)\b[^|;&\n]*?\s-p)([^\s|;&]+)`)
	curlCredential = regexp.MustCompile(`(\bcurl\b[^|;&\n]*?\s(?:-u|--user)[\s=]*["']?[^\s:"']+:)([^\s"']+)`)
)

// redact removes values that look like credentials. It errs on the side of
// hiding too much: the caller can still see that a value is there.
func redact(s string) string {
	s = pemPattern.ReplaceAllString(s, redacted)
	s = userinfo.ReplaceAllString(s, "${1}"+redacted+"@")
	s = jwtPattern.ReplaceAllString(s, redacted)
	s = prefixPattern.ReplaceAllString(s, redacted)
	s = bearerPattern.ReplaceAllStringFunc(s, func(m string) string {
		p := bearerPattern.FindStringSubmatch(m)
		// "basic authentication" is prose, not a credential.
		if strings.IndexFunc(p[3], func(r rune) bool { return !unicode.IsLower(r) }) < 0 {
			return m
		}
		return p[1] + p[2] + redacted
	})
	hide := func(re *regexp.Regexp, value int) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			p := re.FindStringSubmatch(m)
			v := strings.Trim(p[value], `"'`)
			// A variable such as $http_authorization names a value, it is not one.
			if v == "" || strings.HasPrefix(v, "[redacted") || strings.HasPrefix(v, "$") && !strings.ContainsAny(v, " ") {
				return m
			}
			quote := ""
			if q := p[value][0]; q == '"' || q == '\'' {
				quote = string(q)
			}
			return strings.Join(p[1:value], "") + quote + redacted + quote
		})
	}
	hide(secretHeader, 2)
	hide(secretPair, 3)
	hide(secretOption, 2)
	hide(mysqlPassword, 2)
	hide(curlCredential, 2)
	return cookiePattern.ReplaceAllString(s, "${1}"+redacted)
}

// clean makes text from logs and files safe to show: no terminal codes and no
// characters that hide or reorder what is written.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = ansiPattern.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20, r >= 0x7f && r < 0xa0,
			r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x206f, r == 0xfeff,
			r >= 0xe0000 && r <= 0xe0fff, r >= 0xfe00 && r <= 0xfe0f:
			return -1
		}
		return r
	}, s)
}

// safeText prepares a block of text. It says so when it had to cut.
func safeText(s string) string {
	s = redact(clean(s))
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = cut(l, maxLine)
	}
	s = strings.Join(lines, "\n")
	if len(s) > maxText {
		at := strings.LastIndexByte(s[:maxText], '\n')
		if at <= 0 {
			at = maxText
		}
		s = strings.ToValidUTF8(s[:at], "") + "\n[cut here, the rest is too long to show]"
	}
	return s
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

var jsonString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// safeJSON encodes v and applies the same treatment to every string in it, so
// a tool cannot forget to.
func safeJSON(v any) (string, error) {
	raw, err := encode(v)
	if err != nil {
		return "", err
	}
	return jsonString.ReplaceAllStringFunc(raw, func(lit string) string {
		var s string
		if json.Unmarshal([]byte(lit), &s) != nil {
			return lit
		}
		safe := cut(redact(clean(s)), 2*maxLine)
		if safe == s {
			return lit
		}
		out, err := encode(safe)
		if err != nil {
			return `""`
		}
		return out
	}), nil
}

// encode is json.Marshal without turning & and < into \u0026 and \u003c, which
// cost tokens and make URLs hard to read.
func encode(v any) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

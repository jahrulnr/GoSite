package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		`password=hunter2&next=/x`:                                    `password=[redacted]&next=/x`,
		`{"api_key": "abc", "n": 1}`:                                  `{"api_key": "[redacted]", "n": 1}`,
		`{\"token\":\"abc\"}`:                                         `{\"token\":\"[redacted]\"}`,
		`PGPASSWORD=x pg_dump`:                                        `PGPASSWORD=[redacted] pg_dump`,
		`backup --password hunter2 -v`:                                `backup --password [redacted] -v`,
		`mysqldump -uroot -phunter2 db`:                               `mysqldump -uroot -p[redacted] db`,
		`curl -s -u admin:pw https://x`:                               `curl -s -u admin:[redacted] https://x`,
		`postgres://u:p4ss@db:5432/x`:                                 `postgres://u:[redacted]@db:5432/x`,
		`Authorization: Bearer abc.DEF-123`:                           `Authorization: Bearer [redacted]`,
		`proxy_set_header X-Api-Key abc123;`:                          `proxy_set_header X-Api-Key [redacted];`,
		`proxy_set_header Authorization "Basic YWxhZGRpbjpvcA";`:      `proxy_set_header Authorization "[redacted]";`,
		`Cookie: a=b; c=d`:                                            `Cookie: [redacted]`,
		`key gs_pat_abcdefghijklmnop end`:                             `key [redacted] end`,
		`eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc-_x`:                 `[redacted]`,
		"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----": `[redacted]`,

		// Not secrets.
		`proxy_set_header Authorization $http_authorization;`: `proxy_set_header Authorization $http_authorization;`,
		`ssl_certificate_key /etc/ssl/key.pem;`:               `ssl_certificate_key /etc/ssl/key.pem;`,
		`server_tokens off;`:                                  `server_tokens off;`,
		`basic authentication required`:                       `basic authentication required`,
		`http://app:3000/path`:                                `http://app:3000/path`,
		`auth_basic_user_file /etc/htpasswd;`:                 `auth_basic_user_file /etc/htpasswd;`,
	} {
		assert.Equal(t, want, redact(in))
		assert.Equal(t, want, redact(redact(in)), "twice is the same as once")
	}
}

func TestClean(t *testing.T) {
	assert.Equal(t, "red ok\n\tx", clean("\x1b[31mred\x1b[0m\u200b \u202eok\u2066\n\tx\x00\U000E0041\U000E007F"))
	assert.Equal(t, "naïve 日本 \uFFFD", clean("naïve 日本 \xff"))
}

func TestSafeText(t *testing.T) {
	long := safeText(strings.Repeat("a line of text\n", 5000))
	assert.Less(t, len(long), maxText+100)
	assert.True(t, strings.HasSuffix(long, "too long to show]"))
	assert.LessOrEqual(t, len(safeText(strings.Repeat("é", 2000))), maxLine+3)
}

func TestSafeJSON(t *testing.T) {
	out, err := safeJSON(map[string]any{"a": "x \"password=abc\" \\ <b>&", "n": 12, "list": []string{"token: zzz", "\x1b[0m"}})
	require.NoError(t, err)
	var back map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &back), out)
	assert.NotContains(t, out, "abc")
	assert.NotContains(t, out, "zzz")
	assert.Contains(t, out, "<b>&")
	assert.Equal(t, float64(12), back["n"])
}

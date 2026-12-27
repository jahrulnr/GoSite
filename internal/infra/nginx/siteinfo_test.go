package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func template(t *testing.T, name string, data SiteTemplateData) string {
	t.Helper()
	path := filepath.Join("..", "..", "..", "config", "webconfig", name)
	render := RenderStatic
	if name == "site-proxy.conf" {
		render = RenderProxy
	}
	out, err := render(path, data)
	require.NoError(t, err)
	return out
}

func TestDescribeSite_Templates(t *testing.T) {
	static := describeSite("a.test", template(t, "site.conf", SiteTemplateData{Domain: "a.test", Path: "/www/a", SSLCert: "/c", SSLKey: "/k"}), nil)
	assert.Equal(t, "a.test", static.Domain)
	assert.Equal(t, SiteStatic, static.Type)
	assert.Equal(t, "/www/a", static.Root)
	assert.Equal(t, "/c", static.CertPath)
	assert.Equal(t, "/storage/logs/access-a.test.log", static.AccessLog)
	assert.True(t, static.SSL())
	assert.Empty(t, static.Aliases)

	proxy := describeSite("b.test", template(t, "site-proxy.conf", SiteTemplateData{Domain: "b.test", Upstream: "http://app:3000", SSLCert: "/c", SSLKey: "/k"}), nil)
	assert.Equal(t, SiteProxy, proxy.Type)
	assert.Equal(t, "http://app:3000", proxy.Upstream)
}

func TestDescribeSite_HandWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		conf, src string
		want      SiteInfo
	}{
		"file name is not the domain": {"shop", `server { listen 80; server_name shop.test www.shop.test; root /srv/shop; }`,
			SiteInfo{Domain: "shop.test", Aliases: []string{"www.shop.test"}, Type: SiteStatic, Root: "/srv/shop"}},
		"redirect block first": {"x.test", `server { listen 80; server_name x.test; return 301 https://x.test$request_uri; }
			server { listen 443 ssl; server_name x.test; ssl_certificate /c; ssl_certificate_key /k; location / { proxy_pass http://u; } }`,
			SiteInfo{Domain: "x.test", Type: SiteProxy, Upstream: "http://u", CertPath: "/c", KeyPath: "/k"}},
		"api next to files": {"spa.test", `server { server_name spa.test; root /www/spa; location / { try_files $uri /index.html; } location /api { proxy_pass http://api:8000; } }`,
			SiteInfo{Domain: "spa.test", Type: SiteStatic, Root: "/www/spa"}},
		"php": {"php.test", `server { server_name php.test; root /www/php; location ~ \.php$ { fastcgi_pass unix:/run/php.sock; } }`,
			SiteInfo{Domain: "php.test", Type: SiteCustom, Root: "/www/php"}},
		"wildcard only": {"wild", `server { server_name *.wild.test ~^api\d+$; return 404; }`,
			SiteInfo{Domain: "wild", Aliases: []string{"*.wild.test", `~^api\d+$`}, Type: SiteCustom}},
		"commented out names": {"c.test", "server {\n # server_name old.test;\n server_name c.test; # server_name x;\n root /www/c;\n}",
			SiteInfo{Domain: "c.test", Type: SiteStatic, Root: "/www/c"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := describeSite(tc.conf, tc.src, nil)
			tc.want.Conf, tc.want.Content = tc.conf, tc.src
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDescribeSite_BrokenFileIsStillListed(t *testing.T) {
	got := describeSite("bad.test", "server {\n listen 80\n}\n", nil)
	assert.Equal(t, "bad.test", got.Domain)
	assert.Equal(t, SiteCustom, got.Type)
	assert.Contains(t, got.Problem, "line 2")
	assert.NotEmpty(t, describeSite("empty.test", "# nothing\n", nil).Problem)
}

func TestDescribeSite_FollowsIncludesButNeverEditsThem(t *testing.T) {
	load := func(string) []includedFile {
		return []includedFile{{path: "/etc/nginx/snippets/app.conf", content: "root /www/shared;"}}
	}
	src := "server { server_name i.test; include snippets/app.conf; }"
	assert.Equal(t, "/www/shared", describeSite("i.test", src, load).Root)

	root := "/www/other"
	_, err := editSite("i.test", src, load, SiteEdit{Root: &root})
	require.ErrorContains(t, err, "/etc/nginx/snippets/app.conf")
}

func TestDescribeSite_IncludeLoopEnds(t *testing.T) {
	load := func(string) []includedFile { return []includedFile{{path: "/self", content: "include self;"}} }
	_ = describeSite("l.test", "server { server_name l.test; include self; }", load)
}

const handEdited = `# keep me
server {
	listen 80;
	server_name app.test www.app.test;
	if ($host = app.test) { return 307 https://$host$request_uri; }
}

server {
	listen 443 ssl;
	server_name app.test www.app.test;   # odd   spacing
	ssl_certificate /etc/letsencrypt/live/app.test/fullchain.pem; # managed by Certbot
	ssl_certificate_key /etc/letsencrypt/live/app.test/privkey.pem; # managed by Certbot
	access_log /storage/logs/access-app.test.log main;
	client_max_body_size 200m;
	location /ws { proxy_pass http://old:3000; proxy_read_timeout 1h; }
	location / { proxy_pass http://old:3000; add_header X-App "app.test"; }
	location /other { proxy_pass http://other:1; }
}
`

func TestEditSite_ChangesOnlyTheValue(t *testing.T) {
	upstream := "http://new:4000"
	got, err := editSite("app.test", handEdited, nil, SiteEdit{Upstream: &upstream})
	require.NoError(t, err)
	want := strings.ReplaceAll(handEdited, "http://old:3000", upstream)
	assert.Equal(t, want, got)
}

func TestEditSite_RenameKeepsCertificateAndAliases(t *testing.T) {
	domain := "new.test"
	got, err := editSite("app.test", handEdited, nil, SiteEdit{Domain: &domain})
	require.NoError(t, err)
	assert.Contains(t, got, "server_name new.test www.app.test;   # odd   spacing")
	assert.Contains(t, got, "if ($host = new.test)")
	assert.Contains(t, got, "access-new.test.log")
	assert.Contains(t, got, "live/app.test/fullchain.pem; # managed by Certbot")
	assert.Contains(t, got, `X-App "app.test"`)
}

func TestEditSite_RefusesWhatItCannotDo(t *testing.T) {
	root := "/www/x"
	_, err := editSite("app.test", handEdited, nil, SiteEdit{Root: &root})
	require.ErrorContains(t, err, "no root")
	_, err = editSite("x", "server {", nil, SiteEdit{Root: &root})
	require.ErrorContains(t, err, "line 1")
}

func TestSetCertificate(t *testing.T) {
	t.Run("replaces the pair of this domain only", func(t *testing.T) {
		src := handEdited + "server { listen 443 ssl; server_name z.test; ssl_certificate /z; ssl_certificate_key /zk; }\n"
		got, err := setCertificate("app.test", src, nil, "/m/cert", "/m/key")
		require.NoError(t, err)
		assert.Contains(t, got, "ssl_certificate /m/cert; # managed by Certbot")
		assert.Contains(t, got, "ssl_certificate_key /m/key; # managed by Certbot")
		assert.Contains(t, got, "ssl_certificate /z;")
	})
	t.Run("adds a listener to a plain site", func(t *testing.T) {
		got, err := setCertificate("p.test", "server {\n    listen 80;\n    server_name p.test;\n    root /www/p;\n}\n", nil, "/c", "/k")
		require.NoError(t, err)
		assert.Equal(t, "server {\n    listen 80;\n    server_name p.test;\n    listen 443 ssl;\n    ssl_certificate /c;\n    ssl_certificate_key /k;\n    root /www/p;\n}\n", got)
	})
	t.Run("drops the second pair of the old certificate", func(t *testing.T) {
		got, err := setCertificate("d.test", "server { listen 443 ssl; server_name d.test; ssl_certificate /rsa; ssl_certificate_key /rsak; ssl_certificate /ec; ssl_certificate_key /eck; }", nil, "/c", "/k")
		require.NoError(t, err)
		assert.NotContains(t, got, "/ec")
		assert.Contains(t, got, "ssl_certificate /c; ssl_certificate_key /k;")
	})
}

func TestDropDuplicateReuseport(t *testing.T) {
	data := SiteTemplateData{Domain: "a.test", Path: "/www/a", SSLCert: "/c", SSLKey: "/k"}
	def, err := os.ReadFile("../../../config/nginx/http.d/default.conf")
	require.NoError(t, err)
	site := "server { listen 443 quic reuseport; listen 443 ssl; listen [::]:443 quic reuseport; root " + data.Path + "; }"
	assert.Equal(t, "server { listen 443 quic; listen 443 ssl; listen [::]:443 quic; root /www/a; }", dropDuplicateReuseport(site, []string{string(def)}))
	assert.Equal(t, site, dropDuplicateReuseport(site, []string{"server { listen 8443 quic reuseport; }"}))
}

func TestSameShape(t *testing.T) {
	data := SiteTemplateData{Domain: "a.test", Path: "/www/a", SSLCert: "/c", SSLKey: "/k"}
	fresh := template(t, "site.conf", data)
	data.SSLCert, data.SSLKey = "/le/fullchain.pem", "/le/privkey.pem"
	certbot := template(t, "site.conf", data)
	assert.True(t, SameShape(fresh, "# note\n"+certbot))
	assert.False(t, SameShape(fresh, strings.ReplaceAll(fresh, "index index.html;", "index index.html; gzip off;")))
}

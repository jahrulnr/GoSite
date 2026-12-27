package nginxconf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse_KeepsOffsetsOfRawArguments(t *testing.T) {
	src := "server {\n\t# server_name old.test;\n\tserver_name 'a.test' b.test; # tail\n}\n"
	dirs, err := Parse(src)
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	name := First(dirs[0].Block, "server_name")
	require.NotNil(t, name)
	assert.Equal(t, 3, name.Line)
	assert.Equal(t, "a.test", name.Arg(0))
	assert.True(t, name.Args[0].Quoted)
	assert.Equal(t, "'a.test'", src[name.Args[0].Start:name.Args[0].End])
	assert.Equal(t, "b.test", name.Arg(1))
	assert.Equal(t, "}", src[dirs[0].End-1:dirs[0].End])
	assert.Empty(t, name.Arg(9))
}

func TestParse_WordsThatLookLikeSyntax(t *testing.T) {
	src := `location ~* ^/(a|b)\.php$ { set $x "${uri};{"; if ($host = a.test) { return 301 https://${host}$request_uri; } }
rewrite ^/x/(\d{2})$ /y last;`
	// A brace inside an unquoted regex ends the word in nginx too, so nginx
	// itself rejects the rewrite line. The rest must parse.
	_, err := Parse(src)
	require.Error(t, err)

	dirs, err := Parse(strings.Split(src, "\n")[0])
	require.NoError(t, err)
	loc := dirs[0]
	assert.Equal(t, `^/(a|b)\.php$`, loc.Arg(1))
	assert.Equal(t, "${uri};{", First(loc.Block, "set").Arg(1))
	ifd := First(loc.Block, "if")
	assert.Equal(t, []string{"($host", "=", "a.test)"}, []string{ifd.Arg(0), ifd.Arg(1), ifd.Arg(2)})
	assert.Equal(t, "https://${host}$request_uri", First(ifd.Block, "return").Arg(1))
}

func TestParse_LuaBlockIsOpaque(t *testing.T) {
	src := "server {\n content_by_lua_block {\n  -- a stray }\n  local t = { a = \"}\" }\n }\n root /www/x;\n}\n"
	dirs, err := Parse(src)
	require.NoError(t, err)
	root := First(dirs[0].Block, "root")
	require.NotNil(t, root)
	assert.Equal(t, 6, root.Line)
}

func TestParse_ReportsTheLine(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		line int
	}{
		"unclosed block":    {"server {\n listen 80;\n", 1},
		"stray brace":       {"server {\n}\n}\n", 3},
		"missing semicolon": {"server {\n listen 80\n}\n", 2},
		"unclosed quote":    {"a b;\nadd_header X \"y;\n", 2},
		"empty statement":   {"a b;\n;\n", 2},
		"unterminated":      {"a b;\nroot /www", 2},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(tc.src)
			var perr *ParseError
			require.ErrorAs(t, err, &perr)
			assert.Equal(t, tc.line, perr.Line)
		})
	}
}

func TestParse_ShippedConfigs(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "config")
	count := 0
	require.NoError(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || !strings.HasSuffix(path, ".conf") || strings.Contains(path, "ssl") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = Parse(string(data))
		assert.NoError(t, err, path)
		count++
		return nil
	}))
	assert.Greater(t, count, 5)
}

func TestApply(t *testing.T) {
	out, err := Apply("a OLD c OLD", []Edit{{8, 11, "Y"}, {2, 5, "XX"}, {11, 11, ";"}})
	require.NoError(t, err)
	assert.Equal(t, "a XX c Y;", out)
	_, err = Apply("abcdef", []Edit{{0, 3, ""}, {2, 4, ""}})
	require.Error(t, err)
}

func TestQuote(t *testing.T) {
	assert.Equal(t, "/www/a", Quote("/www/a"))
	assert.Equal(t, `"/www/a b"`, Quote("/www/a b"))
	assert.Equal(t, `""`, Quote(""))
	dirs, err := Parse("x " + Quote(`a "b" \c`) + ";")
	require.NoError(t, err)
	assert.Equal(t, `a "b" \c`, dirs[0].Arg(0))
}

func FuzzParse(f *testing.F) {
	f.Add("server { listen 80; }")
	f.Add("a_by_lua_block { \"")
	f.Add("a ${b;}")
	f.Fuzz(func(t *testing.T, src string) {
		dirs, err := Parse(src)
		if err != nil {
			return
		}
		Walk(dirs, func(d *Directive) bool {
			if d.Start < 0 || d.End > len(src) || d.Start >= d.End {
				t.Fatalf("bad range %d..%d", d.Start, d.End)
			}
			for _, a := range d.Args {
				if a.Start < d.Start || a.End > d.End {
					t.Fatalf("argument outside directive")
				}
			}
			return true
		})
	})
}

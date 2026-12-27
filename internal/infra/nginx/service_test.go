package nginx

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReplaceHttpDIncludeForTest_UsesAbsoluteTempPath(t *testing.T) {
	t.Parallel()

	base := "http {\n\tinclude /etc/nginx/http.d/*.conf;\n}\n"
	got := replaceHttpDIncludeForTest(base, "/etc/nginx/http.d", "/tmp/nginx-default-test.conf")

	assert.Contains(t, got, "include /tmp/nginx-default-test.conf;")
	assert.NotContains(t, got, "http.d//tmp")
}

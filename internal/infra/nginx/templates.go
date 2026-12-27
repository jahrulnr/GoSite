package nginx

import (
	"fmt"
	"os"
	"strings"
)

// SiteTemplateData holds placeholder values for vhost templates.
type SiteTemplateData struct {
	Domain   string
	Path     string
	SSLCert  string
	SSLKey   string
	Upstream string
}

// RenderStatic renders the static site template (site.conf).
func RenderStatic(templatePath string, data SiteTemplateData) (string, error) {
	content, err := os.ReadFile(templatePath)
	if err != nil {
		return "", fmt.Errorf("read static template: %w", err)
	}
	return applyReplacements(string(content), data), nil
}

// RenderProxy renders the reverse-proxy template (site-proxy.conf).
func RenderProxy(templatePath string, data SiteTemplateData) (string, error) {
	content, err := os.ReadFile(templatePath)
	if err != nil {
		return "", fmt.Errorf("read proxy template: %w", err)
	}
	return applyReplacements(string(content), data), nil
}

func applyReplacements(template string, data SiteTemplateData) string {
	repl := map[string]string{
		"<domain>":   data.Domain,
		"<path>":     data.Path,
		"<ssl_cert>": data.SSLCert,
		"<ssl_key>":  data.SSLKey,
		"<upstream>": data.Upstream,
	}
	out := template
	for key, val := range repl {
		out = strings.ReplaceAll(out, key, val)
	}
	return out
}

// Package site lists websites from the nginx config files themselves.
//
// Nothing about a vhost is cached in SQLite, so a file edited by hand, by
// certbot, or by an agent is what the panel and the CLI show next.
package site

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Site types.
const (
	TypeStatic = nginx.SiteStatic
	TypeProxy  = nginx.SiteProxy
	TypeCustom = nginx.SiteCustom
)

// Site is one website: a config file plus its id and label.
type Site struct {
	ID int64
	// Name is the display label, or the domain when none was set.
	Name string
	nginx.SiteInfo
}

// Registry finds sites on disk and gives them stable ids.
type Registry struct {
	nginx *nginx.Service
	meta  *sqlite.SiteMetaRepository
}

// NewRegistry returns a registry reading nginx config from ngx.
func NewRegistry(ngx *nginx.Service, meta *sqlite.SiteMetaRepository) *Registry {
	return &Registry{nginx: ngx, meta: meta}
}

// List returns every site ordered by id, so new sites come last.
func (r *Registry) List(ctx context.Context) ([]Site, error) {
	infos, err := r.nginx.Sites()
	if err != nil {
		return nil, apperror.Wrap(apperror.CodeConfig, "read site configs", err)
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Conf < infos[j].Conf })
	known, err := r.meta.All(ctx)
	if err != nil {
		return nil, apperror.Wrap(apperror.CodeDatabase, "read site ids", err)
	}
	out := make([]Site, 0, len(infos))
	for _, info := range infos {
		m, ok := known[info.Conf]
		if !ok || !m.Seen {
			if m, err = r.meta.Ensure(ctx, info.Conf); err != nil {
				return nil, apperror.Wrap(apperror.CodeDatabase, "assign site id", err)
			}
		}
		out = append(out, newSite(info, m))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func newSite(info nginx.SiteInfo, m sqlite.SiteMeta) Site {
	s := Site{ID: m.ID, Name: m.Label, SiteInfo: info}
	if s.Name == "" {
		s.Name = info.Domain
	}
	return s
}

// Get returns the site with the given id.
func (r *Registry) Get(ctx context.Context, id int64) (Site, error) {
	sites, err := r.List(ctx)
	if err != nil {
		return Site{}, err
	}
	for _, s := range sites {
		if s.ID == id {
			return s, nil
		}
	}
	return Site{}, apperror.New(apperror.CodeNotFound, "website not found")
}

// Find resolves a reference typed by a person or an agent: a config file
// name, a domain, an alias, or a numeric id, in that order.
func (r *Registry) Find(ctx context.Context, ref string) (Site, error) {
	ref = strings.TrimSpace(ref)
	sites, err := r.List(ctx)
	if err != nil {
		return Site{}, err
	}
	name := strings.TrimSuffix(ref, ".conf")
	matchers := []func(Site) bool{
		func(s Site) bool { return s.Conf == name },
		func(s Site) bool { return strings.EqualFold(s.Domain, ref) },
		func(s Site) bool {
			for _, a := range s.Aliases {
				if strings.EqualFold(a, ref) {
					return true
				}
			}
			return false
		},
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		matchers = append(matchers, func(s Site) bool { return s.ID == id })
	}
	for _, match := range matchers {
		var hits []Site
		for _, s := range sites {
			if match(s) {
				hits = append(hits, s)
			}
		}
		switch {
		case len(hits) == 1:
			return hits[0], nil
		case len(hits) > 1:
			files := make([]string, len(hits))
			for i, h := range hits {
				files[i] = h.Conf + ".conf"
			}
			return Site{}, apperror.New(apperror.CodeConflict, ref+" is served by several files, name one of them: "+strings.Join(files, ", "))
		}
	}
	return Site{}, apperror.New(apperror.CodeNotFound, "no site matches "+strconv.Quote(ref))
}

// Read returns the site stored in <conf>.conf.
func (r *Registry) Read(ctx context.Context, conf string) (Site, error) {
	info, err := r.nginx.Site(conf)
	if errors.Is(err, os.ErrNotExist) {
		return Site{}, apperror.New(apperror.CodeNotFound, "website not found")
	}
	if err != nil {
		return Site{}, apperror.Wrap(apperror.CodeConfig, "read site config", err)
	}
	m, err := r.meta.Ensure(ctx, conf)
	if err != nil {
		return Site{}, apperror.Wrap(apperror.CodeDatabase, "assign site id", err)
	}
	return newSite(info, m), nil
}

// Label sets the display label. A label equal to the domain is not stored.
func (r *Registry) Label(ctx context.Context, conf, label, domain string) error {
	if label == domain {
		label = ""
	}
	if err := r.meta.SetLabel(ctx, conf, strings.TrimSpace(label)); err != nil {
		return apperror.Wrap(apperror.CodeDatabase, "label site", err)
	}
	return nil
}

// Rename keeps the id and label when a config file is renamed.
func (r *Registry) Rename(ctx context.Context, from, to string) error {
	if err := r.meta.Rename(ctx, from, to); err != nil {
		return apperror.Wrap(apperror.CodeDatabase, "rename site", err)
	}
	return nil
}

// Forget drops the id and label of a deleted site.
func (r *Registry) Forget(ctx context.Context, conf string) error {
	if err := r.meta.Delete(ctx, conf); err != nil {
		return apperror.Wrap(apperror.CodeDatabase, "forget site", err)
	}
	return nil
}

// Missing lists sites an older database knew about that have no config file.
func (r *Registry) Missing(ctx context.Context) ([]sqlite.SiteMeta, error) {
	if _, err := r.List(ctx); err != nil {
		return nil, err
	}
	known, err := r.meta.All(ctx)
	if err != nil {
		return nil, apperror.Wrap(apperror.CodeDatabase, "read site ids", err)
	}
	var out []sqlite.SiteMeta
	for _, m := range known {
		if !m.Seen {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ExportLegacy rewrites the old websites table from nginx, for a downgrade.
func (r *Registry) ExportLegacy(ctx context.Context, webRoot string) (int, error) {
	sites, err := r.List(ctx)
	if err != nil {
		return 0, err
	}
	missing, err := r.Missing(ctx)
	if err != nil {
		return 0, err
	}
	keep := make([]string, len(missing))
	for i, m := range missing {
		keep[i] = m.Conf
	}
	rows := make([]sqlite.LegacyWebsite, 0, len(sites))
	for _, s := range sites {
		row := sqlite.LegacyWebsite{
			ID: s.ID, Name: s.Name, Path: s.Root, Type: s.Type, Upstream: s.Upstream, SSL: s.SSL(), Active: s.Enabled,
			// Older versions build the file name from the domain.
			Domain: s.Conf,
		}
		if row.Type == TypeCustom {
			row.Type = TypeStatic
		}
		if row.Path == "" {
			row.Path = filepath.Join(webRoot, s.Conf)
		}
		rows = append(rows, row)
	}
	if err := r.meta.ReplaceLegacy(ctx, rows, keep); err != nil {
		return 0, apperror.Wrap(apperror.CodeDatabase, "export legacy websites", err)
	}
	return len(rows), nil
}

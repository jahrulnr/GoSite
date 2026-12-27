package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// SiteMeta is what gosite remembers about a site that nginx config cannot
// express: a stable id and a display label.
type SiteMeta struct {
	ID    int64
	Conf  string
	Label string
	// Seen is false for rows carried over from an older database whose config
	// file has never been found on disk.
	Seen bool
}

// SiteMetaRepository persists site ids and labels, keyed by config file name.
type SiteMetaRepository struct {
	db *sql.DB
}

// NewSiteMetaRepository returns a repository backed by db.
func NewSiteMetaRepository(db *sql.DB) *SiteMetaRepository {
	return &SiteMetaRepository{db: db}
}

// All returns every row keyed by conf name.
func (r *SiteMetaRepository) All(ctx context.Context) (map[string]SiteMeta, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conf, label, seen FROM site_meta`)
	if err != nil {
		return nil, fmt.Errorf("list site meta: %w", err)
	}
	defer rows.Close()
	out := map[string]SiteMeta{}
	for rows.Next() {
		var m SiteMeta
		if err := rows.Scan(&m.ID, &m.Conf, &m.Label, &m.Seen); err != nil {
			return nil, fmt.Errorf("scan site meta: %w", err)
		}
		out[m.Conf] = m
	}
	return out, rows.Err()
}

// Ensure marks conf as seen and returns its row, creating one when needed.
func (r *SiteMetaRepository) Ensure(ctx context.Context, conf string) (SiteMeta, error) {
	var m SiteMeta
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO site_meta (conf, seen) VALUES (?, 1)
		ON CONFLICT (conf) DO UPDATE SET seen = 1
		RETURNING id, conf, label, seen
	`, conf).Scan(&m.ID, &m.Conf, &m.Label, &m.Seen)
	if err != nil {
		return SiteMeta{}, fmt.Errorf("ensure site meta: %w", err)
	}
	return m, nil
}

// Rename moves a row to a new conf name, replacing a stale row already there.
func (r *SiteMetaRepository) Rename(ctx context.Context, from, to string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rename site meta: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM site_meta WHERE conf = ?`, to); err != nil {
		return fmt.Errorf("rename site meta: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_meta SET conf = ? WHERE conf = ?`, to, from); err != nil {
		return fmt.Errorf("rename site meta: %w", err)
	}
	return tx.Commit()
}

// SetLabel stores a display label. An empty label falls back to the domain.
func (r *SiteMetaRepository) SetLabel(ctx context.Context, conf, label string) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE site_meta SET label = ? WHERE conf = ?`, label, conf); err != nil {
		return fmt.Errorf("label site: %w", err)
	}
	return nil
}

// Delete forgets a site.
func (r *SiteMetaRepository) Delete(ctx context.Context, conf string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM site_meta WHERE conf = ?`, conf); err != nil {
		return fmt.Errorf("delete site meta: %w", err)
	}
	return nil
}

// LegacyWebsite is a row of the websites table used up to gosite 1.x releases
// that kept vhost data in SQLite.
type LegacyWebsite struct {
	ID       int64
	Name     string
	Domain   string
	Path     string
	Type     string
	Upstream string
	SSL      bool
	Active   bool
}

// ReplaceLegacy rewrites the websites table so an older gosite shows the
// given sites. Rows for the domains in keep stay as they are.
func (r *SiteMetaRepository) ReplaceLegacy(ctx context.Context, sites []LegacyWebsite, keep []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("export legacy websites: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	kept := map[string]bool{}
	for _, domain := range keep {
		kept[domain] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, domain FROM websites`)
	if err != nil {
		return fmt.Errorf("export legacy websites: %w", err)
	}
	var drop []int64
	for rows.Next() {
		var id int64
		var domain string
		if err := rows.Scan(&id, &domain); err != nil {
			_ = rows.Close()
			return fmt.Errorf("export legacy websites: %w", err)
		}
		if !kept[domain] {
			drop = append(drop, id)
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("export legacy websites: %w", err)
	}
	for _, id := range drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM websites WHERE id = ?`, id); err != nil {
			return fmt.Errorf("export legacy websites: %w", err)
		}
	}
	now := time.Now().UTC()
	for _, s := range sites {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO websites (id, name, domain, path, type, upstream, ssl, config, active, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)
		`, s.ID, s.Name, s.Domain, s.Path, s.Type, s.Upstream, s.SSL, s.Active, now, now); err != nil {
			return fmt.Errorf("export legacy website %s: %w", s.Domain, err)
		}
	}
	return tx.Commit()
}

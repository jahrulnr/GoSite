package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/jahrulnr/gosite/internal/config"
	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/control"
	"github.com/jahrulnr/gosite/internal/infra/commander"
	"github.com/jahrulnr/gosite/internal/infra/job"
	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/observability/splunklite"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/cron"
	"github.com/jahrulnr/gosite/internal/service/doctor"
	"github.com/jahrulnr/gosite/internal/service/logs"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/ssl"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// services are the same ones the panel uses, minus the HTTP layer.
type services struct {
	db      *sql.DB
	nginx   *nginx.Service
	sites   *site.Registry
	website *website.Service
	ssl     *ssl.Service
	cron    *cron.Service
	jobs    *sqlite.JobRepository
	worker  *job.Worker
	logs    *logs.Service
	doctor  *doctor.Service
	control *control.Client
	audit   contracts.AuditWriter
}

// newCommandRunner is replaced in tests.
var newCommandRunner = func() contracts.CommandRunner { return commander.NewExecRunner() }

// open wires the services. repair allows the auto-repair the panel does.
func (c *call) open(repair bool) (*services, error) {
	if c.svc != nil {
		return c.svc, nil
	}
	if err := checkStorage(c.cfg.Storage); err != nil {
		return nil, err
	}
	db, err := sqlite.Open(c.cfg.Database)
	if err != nil {
		return nil, apperror.Wrap(apperror.CodeDatabase, "open "+c.cfg.Database, err)
	}
	if err := sqlite.Migrate(db, migrationsDir(c.cfg)); err != nil {
		_ = db.Close()
		return nil, apperror.Wrap(apperror.CodeDatabase, "migrate database", err)
	}

	s := &services{db: db, control: control.NewClient(c.cfg.ControlSocket)}
	s.control.OnMissed = c.missedHook(db)
	s.audit = splunklite.NewAuditWriter(sqlite.NewAuditRepository(db))
	cmd := newCommandRunner()
	s.nginx = nginx.NewServiceFromConfig(c.cfg, cmd, nginx.WithHookBus(s.control))
	s.sites = site.NewRegistry(s.nginx, sqlite.NewSiteMetaRepository(db))
	s.jobs = sqlite.NewJobRepository(db)
	s.worker = job.NewWorker(s.jobs, cmd, 1, job.WithHookBus(s.control), job.WithLock(job.TypeCertbot, s.nginx.Lock))
	s.website = website.NewService(s.sites, s.nginx, c.cfg.WebPath, website.WithHookBus(s.control), website.WithAutoRepair(repair))
	s.ssl = ssl.NewService(s.sites, s.jobs, s.nginx, nil, ssl.WithHookBus(s.control))
	s.cron = cron.NewService(sqlite.NewCronJobRepository(db), s.jobs, s.worker, cron.WithHookBus(s.control))
	s.logs = logs.NewService(c.cfg.LogsDir(), s.sites)
	s.doctor = &doctor.Service{Nginx: s.nginx, Sites: s.sites, SSL: s.ssl, Server: s.control.Status, Version: c.cfg.AppVersion}
	c.svc = s
	return s, nil
}

func (s *services) close() { _ = s.db.Close() }

func checkStorage(dir string) error {
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		return fmt.Errorf("%s not found, this is not the gosite container: %w", dir, os.ErrPermission)
	}
	if err != nil {
		return err
	}
	const writable = 2
	if err := syscall.Access(dir, writable); err != nil {
		return fmt.Errorf("cannot write to %s: %w", dir, os.ErrPermission)
	}
	return nil
}

// migrationsDir falls back to the image path for shells started without the
// container's environment, such as sudo or cron.
func migrationsDir(cfg config.Config) string {
	if _, err := os.Stat(cfg.MigrationsDir); err != nil {
		const image = "/app/migrations"
		if _, err := os.Stat(image); err == nil {
			return image
		}
	}
	return cfg.MigrationsDir
}

// missedHook warns when an enabled plugin wanted an event but the server that
// runs plugins is down.
func (c *call) missedHook(db *sql.DB) func(string) {
	return func(event string) {
		plugins, err := sqlite.NewPluginRepository(db).ListEnabled(context.WithoutCancel(c.ctx))
		if err != nil {
			return
		}
		for _, p := range plugins {
			var m struct {
				Capabilities struct {
					Hooks []string `json:"hooks"`
				} `json:"capabilities"`
			}
			if json.Unmarshal([]byte(p.ManifestJSON), &m) != nil {
				continue
			}
			for _, h := range m.Capabilities.Hooks {
				if h == event {
					c.warn("plugin %s was not told about %s because the gosite server is not running", p.PluginID, event)
				}
			}
		}
	}
}

// record adds the change to the audit log shown in the panel.
func (s *services) record(ctx context.Context, cmd command, args []string, err error) {
	entry := contracts.AuditEntry{
		Timestamp:    time.Now().UTC(),
		UserEmail:    "cli",
		Action:       strings.ReplaceAll(cmd.name, " ", "."),
		ResourceType: strings.Fields(cmd.name)[0],
		Status:       "ok",
		Message:      "gosite " + cmd.name,
	}
	if len(args) > 0 {
		entry.ResourceID = args[0]
		if entry.ResourceType != "cron" {
			entry.Domain = args[0]
		}
	}
	if err != nil {
		var usage *usageError
		if errors.As(err, &usage) {
			return
		}
		entry.Status = "failed"
		_, _, entry.Message = classify(err)
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), entry)
}

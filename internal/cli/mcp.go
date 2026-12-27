package cli

import (
	"fmt"
	"io"

	"github.com/jahrulnr/gosite/internal/contracts"
	dockerinfra "github.com/jahrulnr/gosite/internal/infra/docker"
	"github.com/jahrulnr/gosite/internal/mcpserver"
	"github.com/jahrulnr/gosite/internal/observability/grafanalite"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/docker"
	"github.com/jahrulnr/gosite/internal/service/system"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// runMCP speaks the Model Context Protocol on standard input and output until
// the client hangs up.
func runMCP(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	// Warnings about plugins have nowhere to go here.
	s.control.OnMissed = nil
	var engine contracts.DockerClient = dockerinfra.NoopClient{}
	if client, err := dockerinfra.NewClient(""); err == nil {
		defer client.Close()
		engine = client
	}
	svc := &mcpserver.Service{
		Nginx: s.nginx, Sites: s.sites, Website: s.website, SSL: s.ssl, Cron: s.cron, Jobs: s.jobs, Worker: s.worker,
		Logs: s.logs, Doctor: s.doctor, Metrics: grafanalite.NewService(sqlite.NewTrafficMetricsRepository(s.db)),
		System: system.NewService(c.cfg.LogsDir(), nil, system.CommandAdapter{Runner: newCommandRunner()}),
		Docker: docker.NewService(engine, docker.WithHookBus(s.control)),
		Audit:  s.audit, History: sqlite.NewAuditRepository(s.db), WebRoot: c.cfg.WebPath, Version: c.cfg.AppVersion,
	}
	access := mcpserver.Access{Scopes: mcpserver.ReadScopes, Actor: "mcp", Grant: "the operator starts it as: gosite mcp --allow-changes"}
	if c.on("allow-changes") {
		access.Scopes = append(access.Scopes[:len(access.Scopes):len(access.Scopes)], mcpserver.ChangeScopes...)
	}
	return output{}, svc.ServeStdio(c.ctx, access, &mcp.IOTransport{Reader: io.NopCloser(c.stdin), Writer: nopWriteCloser{c.stdout}})
}

func skillShow(c *call) (output, error) {
	name := ""
	if len(c.args) > 0 {
		name = c.args[0]
	}
	doc, err := mcpserver.SkillFile(name)
	if err != nil {
		return output{}, err
	}
	return output{data: map[string]string{"text": doc}, text: func(w io.Writer) { fmt.Fprint(w, doc) }}, nil
}

func skillExport(c *call) (output, error) {
	if c.json {
		return output{}, usagef("skill export writes a tar archive, use `gosite skill show --json` for text")
	}
	return output{}, mcpserver.ExportSkill(c.stdout)
}

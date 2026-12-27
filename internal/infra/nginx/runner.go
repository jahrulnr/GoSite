package nginx

import (
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/infra/nginx/nginxconf"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// RunnerConfig holds filesystem paths for nginx operations.
type RunnerConfig struct {
	NginxConf string
	NginxBin  string
	PIDFile   string
}

// Runner implements contracts.NginxRunner using a CommandRunner for exec.
type Runner struct {
	cmd contracts.CommandRunner
	cfg RunnerConfig
}

// NewRunner returns a nginx runner backed by cmd.
func NewRunner(cmd contracts.CommandRunner, cfg RunnerConfig) *Runner {
	if cfg.NginxBin == "" {
		cfg.NginxBin = "nginx"
	}
	if cfg.PIDFile == "" {
		cfg.PIDFile = "/var/run/nginx.pid"
	}
	return &Runner{cmd: cmd, cfg: cfg}
}

// IsRunning reports whether the nginx master process is alive.
func (r *Runner) IsRunning() bool {
	_, ok := r.masterPID()
	return ok
}

// masterPID returns the live master process. A PID file left behind by a crash
// or an earlier container may name nothing, a zombie, or another program.
func (r *Runner) masterPID() (int, bool) {
	data, err := os.ReadFile(r.cfg.PIDFile)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		return pid, syscall.Kill(pid, 0) == nil // not Linux
	}
	p, ok := readProcess(pid)
	return pid, ok && p.name == "nginx" && p.state != "Z"
}

type process struct {
	name, state string
	parent      int
}

func readProcess(pid int) (process, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return process{}, false
	}
	// pid (name) state ppid ...
	stat := string(data)
	open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	fields := []string{}
	if open >= 0 && end > open {
		fields = strings.Fields(stat[end+1:])
	}
	if len(fields) < 2 {
		return process{}, false
	}
	parent, _ := strconv.Atoi(fields[1])
	return process{name: stat[open+1 : end], state: fields[0], parent: parent}, true
}

// workers returns the child processes of the master.
func workers(master int) map[int]bool {
	out := map[int]bool{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := readProcess(pid); ok && p.parent == master {
			out[pid] = true
		}
	}
	return out
}

// Start launches nginx when it is not already running.
func (r *Runner) Start(ctx context.Context) error {
	if r.IsRunning() {
		return nil
	}
	result, err := r.cmd.Run(ctx, r.cfg.NginxBin, "-c", r.cfg.NginxConf)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxReloadFailed, "nginx start failed", err)
	}
	if result.ExitCode != 0 {
		msg := strings.TrimSpace(result.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(result.Stdout)
		}
		if msg == "" {
			msg = "nginx start failed"
		}
		return apperror.Wrap(apperror.CodeNginxReloadFailed, msg, nil)
	}
	return nil
}

// Test validates the main nginx configuration.
func (r *Runner) Test(ctx context.Context) error {
	result, err := r.cmd.Run(ctx, r.cfg.NginxBin, "-t", "-c", r.cfg.NginxConf)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "nginx test failed", err)
	}
	if result.ExitCode != 0 || !strings.Contains(result.Stdout+result.Stderr, "syntax is ok") {
		msg := strings.TrimSpace(result.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(result.Stdout)
		}
		return apperror.Wrap(apperror.CodeNginxTestFailed, msg, nil)
	}
	return nil
}

// TestWithConfig validates nginx using a temporary config file.
func (r *Runner) TestWithConfig(ctx context.Context, confPath string) error {
	result, err := r.cmd.Run(ctx, r.cfg.NginxBin, "-t", "-c", confPath)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "nginx test failed", err)
	}
	if result.ExitCode != 0 || !strings.Contains(result.Stdout+result.Stderr, "syntax is ok") {
		msg := strings.TrimSpace(result.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(result.Stdout)
		}
		return apperror.Wrap(apperror.CodeNginxTestFailed, msg, nil)
	}
	return nil
}

// reloadTimeout is how long nginx gets to start workers with the new config.
const reloadTimeout = 10 * time.Second

// Reload makes nginx load the config and checks that it did. `nginx -s reload`
// only delivers a signal: when the master cannot apply the config, for example
// because a port is taken, it logs the reason and keeps the old config.
func (r *Runner) Reload(ctx context.Context) error {
	master, known := r.masterPID()
	var before map[int]bool
	if known {
		before = workers(master)
	}
	logged := r.errorLogSize()
	if err := r.signalReload(ctx); err != nil {
		return err
	}
	if len(before) == 0 {
		return nil // just started, or processes are not visible from here
	}
	deadline := time.Now().Add(reloadTimeout)
	for {
		for pid := range workers(master) {
			if !before[pid] {
				return nil
			}
		}
		reason := r.errorLogSince(logged)
		if reason == "" && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
			continue
		}
		msg := "nginx kept its old config"
		if reason != "" {
			msg += ": " + reason
		}
		return apperror.Wrap(apperror.CodeNginxReloadFailed, msg, nil)
	}
}

func (r *Runner) signalReload(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		result, err := r.cmd.Run(ctx, r.cfg.NginxBin, "-s", "reload")
		if err != nil {
			return apperror.Wrap(apperror.CodeNginxReloadFailed, "nginx reload failed", err)
		}
		if result.ExitCode == 0 {
			return nil
		}
		msg := strings.TrimSpace(result.Stderr)
		// A master that has just started may not have written its PID yet.
		if attempt < 10 && strings.Contains(msg, "nginx.pid") {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if msg == "" {
			msg = "nginx reload failed"
		}
		return apperror.Wrap(apperror.CodeNginxReloadFailed, msg, nil)
	}
}

// errorLog returns the main error log, where a failed reload is explained.
func (r *Runner) errorLog() string {
	src, err := os.ReadFile(r.cfg.NginxConf)
	if err != nil {
		return ""
	}
	tree, err := nginxconf.Parse(string(src))
	if err != nil {
		return ""
	}
	for _, d := range tree {
		if d.Name == "error_log" && len(d.Args) > 0 {
			return d.Args[0].Value
		}
	}
	return ""
}

func (r *Runner) errorLogSize() int64 {
	info, err := os.Stat(r.errorLog())
	if err != nil {
		return 0
	}
	return info.Size()
}

// errorLogSince returns the reason in the first fatal line after offset. Retried binds
// end with a summary line, so it waits for that instead of giving up early.
func (r *Runner) errorLogSince(offset int64) string {
	f, err := os.Open(r.errorLog())
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.NewSectionReader(f, offset, 64<<10))
	if err != nil {
		return ""
	}
	first := ""
	for _, line := range strings.Split(string(data), "\n") {
		_, msg, ok := strings.Cut(line, "[emerg] ")
		if !ok {
			continue
		}
		if _, rest, ok := strings.Cut(msg, ": "); ok {
			msg = rest
		}
		if first == "" {
			first = msg
		}
		if !strings.Contains(msg, "bind()") || strings.Contains(msg, "still could not") {
			return first
		}
	}
	return ""
}

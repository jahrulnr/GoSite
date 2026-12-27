package nginx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/jahrulnr/gosite/internal/infra/nginx/nginxconf"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// LockWait is how long a change waits for another gosite process.
const LockWait = 30 * time.Second

// Lock serialises config changes across the panel, the CLI, and certbot jobs.
// The returned function releases the lock.
func (s *Service) Lock(ctx context.Context) (func(), error) {
	return s.lockFor(ctx, LockWait)
}

func (s *Service) lockFor(ctx context.Context, wait time.Duration) (func(), error) {
	if s.paths.Storage == "" {
		return func() {}, nil
	}
	path := filepath.Join(s.paths.Storage, "webconfig", ".gosite.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open config lock: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("lock config: %w", err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, apperror.New(apperror.CodeBusy, "another gosite change is still running, try again shortly")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Hash identifies one version of a config file.
func Hash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:8])
}

// Change is a set of edits to site.d and active.d applied as one unit.
type Change struct {
	// Write maps a conf name to its new content.
	Write map[string]string
	// Enable maps a conf name to its wanted state. Absent means unchanged.
	Enable map[string]bool
	// Remove lists confs to delete, link included.
	Remove []string
}

// ChangeOptions controls how a change is checked.
type ChangeOptions struct {
	// DryRun checks the change and touches nothing.
	DryRun bool
	// RepairSite lets the documented auto-repair fix the changed files.
	RepairSite bool
	// RepairOthers lets it fix configs that were already failing before the
	// change. Without it such a tree makes the change fail.
	RepairOthers bool
	// TestDisabled also runs nginx -t on files that stay disabled.
	TestDisabled bool
}

// ChangeResult reports what happened.
type ChangeResult struct {
	Reloaded bool
	Repairs  []RepairAction
	Backups  []string
}

// Apply validates a change against a copy of the whole live config, then
// writes it and reloads nginx. When the reload fails, the previous files come
// back. The caller must hold Lock.
func (s *Service) Apply(ctx context.Context, ch Change, opt ChangeOptions) (ChangeResult, error) {
	var res ChangeResult
	plan, err := s.plan(ch)
	if err != nil {
		return res, err
	}

	if plan.touchesLive {
		for conf, content := range plan.write {
			if plan.live[conf] {
				plan.write[conf] = dropDuplicateReuseport(content, s.otherLiveConfigs(plan, conf))
			}
		}
		repairs, err := s.testPlan(ctx, plan, opt)
		if err != nil {
			return res, err
		}
		res.Repairs = repairs
	} else if opt.TestDisabled {
		for conf, content := range plan.write {
			if err := s.TestConfig(ctx, conf, content); err != nil {
				return res, err
			}
		}
	}
	if opt.DryRun {
		return res, nil
	}

	payload := s.reloadPayload()
	if plan.touchesLive {
		if _, err := s.hooks.Dispatch(ctx, "nginx.before_reload", payload); err != nil {
			return res, err
		}
	}
	if res.Backups, err = s.backupPlan(ctx, plan); err != nil {
		return res, err
	}
	undo, err := s.commit(plan)
	if err != nil {
		undo()
		return res, fmt.Errorf("write site config: %w", err)
	}
	if !plan.touchesLive {
		return res, nil
	}
	err = s.EnsureRunning(ctx)
	if err == nil {
		err = s.runner.Reload(ctx)
	}
	if err != nil {
		undo()
		_ = s.runner.Reload(context.WithoutCancel(ctx))
		return res, err
	}
	res.Reloaded = true
	_, _ = s.hooks.Dispatch(ctx, "nginx.after_reload", payload)
	return res, nil
}

// plannedChange is a Change resolved against the files on disk.
type plannedChange struct {
	write  map[string]string
	remove map[string]bool
	enable map[string]bool
	// live is the set of confs nginx reads after the change.
	live map[string]bool
	// file is where each conf lives on disk.
	file        map[string]string
	touchesLive bool
}

func (s *Service) plan(ch Change) (*plannedChange, error) {
	p := &plannedChange{write: map[string]string{}, remove: map[string]bool{}, enable: map[string]bool{}, live: map[string]bool{}, file: map[string]string{}}
	names, err := s.confNames()
	if err != nil {
		return nil, err
	}
	before := map[string]bool{}
	for _, conf := range names {
		info, err := s.Site(conf)
		if err != nil {
			continue
		}
		p.file[conf] = info.File
		before[conf] = info.Enabled
		p.live[conf] = info.Enabled
	}
	for conf, content := range ch.Write {
		if !validConfName(conf) {
			return nil, apperror.New(apperror.CodeValidation, "site name not valid")
		}
		p.write[conf] = content
		if p.file[conf] == "" {
			p.file[conf] = filepath.Join(s.paths.SiteD, conf+".conf")
		}
		p.touchesLive = p.touchesLive || before[conf]
	}
	for _, conf := range ch.Remove {
		p.remove[conf] = true
		p.live[conf] = false
		p.touchesLive = p.touchesLive || before[conf]
	}
	for conf, on := range ch.Enable {
		if p.file[conf] == "" {
			return nil, apperror.New(apperror.CodeNotFound, "site config not found")
		}
		if before[conf] == on {
			continue
		}
		p.enable[conf] = on
		p.live[conf] = on
		p.touchesLive = true
		if on && p.write[conf] == "" {
			// Read it in, so options such as reuseport can be reconciled.
			if data, err := os.ReadFile(p.file[conf]); err == nil {
				p.write[conf] = string(data)
			}
		}
	}
	return p, nil
}

// otherLiveConfigs returns every config nginx reads besides conf itself.
func (s *Service) otherLiveConfigs(p *plannedChange, conf string) []string {
	var out []string
	defaults, _ := filepath.Glob(filepath.Join(filepath.Dir(s.paths.DefaultConf), "*.conf"))
	for _, path := range defaults {
		if data, err := os.ReadFile(path); err == nil {
			out = append(out, string(data))
		}
	}
	for other, on := range p.live {
		if !on || other == conf {
			continue
		}
		if content, ok := p.write[other]; ok {
			out = append(out, content)
		} else if data, err := os.ReadFile(p.file[other]); err == nil {
			out = append(out, string(data))
		}
	}
	return out
}

func (s *Service) testPlan(ctx context.Context, p *plannedChange, opt ChangeOptions) ([]RepairAction, error) {
	repairs, err := s.testStaged(ctx, p, opt.RepairSite)
	if err == nil {
		return repairs, nil
	}
	if baseErr := s.Test(ctx); baseErr == nil {
		return nil, err
	} else if !opt.RepairOthers {
		return nil, apperror.Wrap(apperror.CodeNginxBroken,
			"nginx config was already failing before this change, nothing was changed: "+apperror.From(baseErr).Message, baseErr)
	}
	fixed, repairErr := s.TestAndRepair(ctx)
	if repairErr != nil {
		return nil, repairErr
	}
	repairs, err = s.testStaged(ctx, p, opt.RepairSite)
	return append(fixed, repairs...), err
}

// testStaged runs nginx -t on a copy of the live tree with the change in it.
func (s *Service) testStaged(ctx context.Context, p *plannedChange, repair bool) ([]RepairAction, error) {
	runner, ok := s.repairableRunner()
	if !ok {
		return nil, s.runner.Test(ctx)
	}
	fail := func(err error) error {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "prepare nginx test: "+err.Error(), err)
	}
	stage, err := os.MkdirTemp("", "gosite-stage-")
	if err != nil {
		return nil, fail(err)
	}
	defer os.RemoveAll(stage)
	for conf, on := range p.live {
		if !on {
			continue
		}
		dst := filepath.Join(stage, conf+".conf")
		if content, ok := p.write[conf]; ok {
			err = os.WriteFile(dst, []byte(content), 0o644)
		} else {
			err = os.Symlink(p.file[conf], dst)
		}
		if err != nil {
			return nil, fail(err)
		}
	}
	base, err := os.ReadFile(s.paths.GlobalConf)
	if err != nil {
		return nil, fail(err)
	}
	adjusted, err := s.redirectSites(string(base), filepath.Join(stage, "*.conf"))
	if err != nil {
		return nil, fail(err)
	}
	rename := []string{stage + "/", s.paths.SiteD + "/"}
	if !repair {
		return nil, s.testMain(ctx, adjusted, rename...)
	}

	main, cleanup, err := writeTemp(filepath.Dir(s.paths.GlobalConf), ".gosite-test-*.conf", adjusted)
	if err != nil {
		return nil, fail(err)
	}
	defer cleanup()
	cfg := s.repairConfig()
	cfg.AllowPrefixes = []string{stage}
	cfg.ConfPath = main
	actions, err := runner.TestAndRepair(ctx, cfg)
	if err != nil {
		return nil, s.testError(err, append(rename, main, s.paths.GlobalConf)...)
	}
	for conf := range p.write {
		if p.live[conf] {
			if data, err := os.ReadFile(filepath.Join(stage, conf+".conf")); err == nil {
				p.write[conf] = string(data)
			}
		}
	}
	for i := range actions {
		actions[i].File = strings.Replace(actions[i].File, stage+"/", s.paths.SiteD+"/", 1)
	}
	return actions, nil
}

// redirectSites points the include of active.d (or site.d on old installs) at
// another pattern.
func (s *Service) redirectSites(mainConf, pattern string) (string, error) {
	dirs, err := nginxconf.Parse(mainConf)
	if err != nil {
		return "", fmt.Errorf("nginx.conf: %w", err)
	}
	var edits []nginxconf.Edit
	nginxconf.Walk(dirs, func(d *nginxconf.Directive) bool {
		if d.Name == "include" && s.isSitesInclude(d.Arg(0)) {
			text := pattern
			if len(edits) > 0 {
				text = filepath.Join(filepath.Dir(pattern), "none", "*.conf")
			}
			edits = append(edits, nginxconf.Edit{Start: d.Args[0].Start, End: d.Args[0].End, Text: nginxconf.Quote(text)})
		}
		return true
	})
	if len(edits) == 0 {
		return "", errors.New("nginx.conf does not include " + s.paths.ActiveD + "/*.conf, so no site is served")
	}
	return nginxconf.Apply(mainConf, edits)
}

func (s *Service) isSitesInclude(pattern string) bool {
	if filepath.Base(pattern) != "*.conf" {
		return false
	}
	dir := filepath.Dir(pattern)
	for _, want := range []string{s.paths.ActiveD, s.paths.SiteD, "/storage/webconfig/active.d", "/storage/webconfig/site.d"} {
		if dir == want {
			return true
		}
		if same, err := sameFile(dir, want); err == nil && same {
			return true
		}
	}
	return false
}

// backupPlan keeps a copy of every file about to be replaced or deleted.
func (s *Service) backupPlan(ctx context.Context, p *plannedChange) ([]string, error) {
	var out []string
	for _, conf := range sortedKeys(p.write, p.remove) {
		current, err := os.ReadFile(p.file[conf])
		if errors.Is(err, fs.ErrNotExist) || err == nil && p.write[conf] == string(current) && !p.remove[conf] {
			continue
		}
		if err != nil {
			return out, fmt.Errorf("backup site config: %w", err)
		}
		path, err := s.writeBackup(conf, current)
		if err != nil {
			return out, fmt.Errorf("backup site config: %w", err)
		}
		out = append(out, path)
	}
	return out, nil
}

func sortedKeys(write map[string]string, remove map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for k := range write {
		seen[k] = true
		out = append(out, k)
	}
	for k := range remove {
		if !seen[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// commit writes the plan. The returned function restores the previous state
// and is valid even when commit fails part way.
func (s *Service) commit(p *plannedChange) (undo func(), err error) {
	var steps []func()
	undo = func() {
		for i := len(steps) - 1; i >= 0; i-- {
			steps[i]()
		}
	}
	save := func(path string) error {
		restore, err := snapshot(path)
		if err == nil {
			steps = append(steps, restore)
		}
		return err
	}
	for conf, content := range p.write {
		path := p.file[conf]
		if current, err := os.ReadFile(path); err == nil && string(current) == content {
			continue
		}
		if err := save(path); err != nil {
			return undo, err
		}
		if err := writeFileAtomic(path, []byte(content)); err != nil {
			return undo, err
		}
	}
	for conf, on := range p.enable {
		link := filepath.Join(s.paths.ActiveD, conf+".conf")
		site := filepath.Join(s.paths.SiteD, conf+".conf")
		if err := save(link); err != nil {
			return undo, err
		}
		if on {
			if err := os.MkdirAll(s.paths.ActiveD, 0o755); err != nil {
				return undo, err
			}
			if err := os.Symlink(site, link); err != nil {
				return undo, err
			}
			continue
		}
		// A real file in active.d is the only copy of a hand-made site. Park it
		// in site.d instead of deleting it.
		if info, err := os.Lstat(link); err == nil && info.Mode().IsRegular() {
			if _, err := os.Lstat(site); err == nil {
				return undo, apperror.New(apperror.CodeConflict, "active.d and site.d hold different files for this site; remove one first")
			}
			if err := save(site); err != nil {
				return undo, err
			}
			if err := os.Rename(link, site); err != nil {
				return undo, err
			}
			continue
		}
		if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return undo, err
		}
	}
	for conf := range p.remove {
		for _, path := range []string{filepath.Join(s.paths.ActiveD, conf+".conf"), filepath.Join(s.paths.SiteD, conf+".conf")} {
			if err := save(path); err != nil {
				return undo, err
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return undo, err
			}
		}
	}
	return undo, nil
}

// snapshot remembers a path (missing, link, or file) and returns a function
// that puts it back.
func snapshot(path string) (func(), error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return func() { _ = os.Remove(path) }, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return nil, err
		}
		return func() { _ = os.Remove(path); _ = os.Symlink(target, path) }, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return func() {
		if err := writeFileAtomic(path, data); err == nil {
			_ = os.Chmod(path, info.Mode().Perm())
		}
	}, nil
}

// writeFileAtomic replaces path in one step, so nginx never reads a half
// written file. It keeps the mode and owner of an existing file and writes
// through a symlink rather than replacing it.
func writeFileAtomic(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			_ = f.Chown(int(st.Uid), int(st.Gid))
		}
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeBackup stores content under webconfig/backups without ever replacing
// an earlier backup.
func (s *Service) writeBackup(conf string, content []byte) (string, error) {
	if err := os.MkdirAll(s.paths.Backups, 0o755); err != nil {
		return "", err
	}
	stamp := time.Now().Unix()
	for n := 0; ; n++ {
		name := fmt.Sprintf("%s-%d.conf", conf, stamp)
		if n > 0 {
			name = fmt.Sprintf("%s-%d.%d.conf", conf, stamp, n)
		}
		path := filepath.Join(s.paths.Backups, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(content)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		return path, err
	}
}

// Backup is one saved version of a site config.
type Backup struct {
	Name    string    `json:"name"`
	SavedAt time.Time `json:"saved_at"`
	Hash    string    `json:"hash"`
	Bytes   int64     `json:"bytes"`
}

// Backups lists saved versions of a site, newest first.
func (s *Service) Backups(conf string) ([]Backup, error) {
	entries, err := os.ReadDir(s.paths.Backups)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Backup{}
	for _, e := range entries {
		at, ok := backupTime(conf, e.Name())
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.paths.Backups, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, Backup{Name: e.Name(), SavedAt: at, Hash: Hash(string(data)), Bytes: int64(len(data))})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SavedAt.Equal(out[j].SavedAt) {
			return len(out[i].Name) > len(out[j].Name) || len(out[i].Name) == len(out[j].Name) && out[i].Name > out[j].Name
		}
		return out[i].SavedAt.After(out[j].SavedAt)
	})
	return out, nil
}

// ReadBackup returns one saved version of a site config.
func (s *Service) ReadBackup(conf, name string) (string, error) {
	if _, ok := backupTime(conf, name); !ok {
		return "", apperror.New(apperror.CodeNotFound, "no such backup for this site")
	}
	data, err := os.ReadFile(filepath.Join(s.paths.Backups, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", apperror.New(apperror.CodeNotFound, "no such backup for this site")
	}
	return string(data), err
}

// backupTime parses "<conf>-<unix>[.n].conf".
func backupTime(conf, name string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, conf+"-")
	if !ok {
		return time.Time{}, false
	}
	rest, ok = strings.CutSuffix(rest, ".conf")
	if !ok {
		return time.Time{}, false
	}
	stamp, n, more := strings.Cut(rest, ".")
	unix, err := parseDigits(stamp)
	if err != nil {
		return time.Time{}, false
	}
	if more {
		if _, err := parseDigits(n); err != nil {
			return time.Time{}, false
		}
	}
	return time.Unix(unix, 0).UTC(), true
}

func parseDigits(s string) (int64, error) {
	if s == "" || len(s) > 18 {
		return 0, errors.New("not a number")
	}
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

// Package cli implements the gosite command line.
//
// It is written for scripts and agents first: every command prints one JSON
// document with --json, exits with a code that says what went wrong, never
// prompts, and shares its rules with the web panel.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/jahrulnr/gosite/internal/config"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Exit codes. They are part of the interface: add, never renumber.
const (
	ExitOK         = 0
	ExitError      = 1 // anything not listed below, or doctor found an error
	ExitUsage      = 2 // unknown command, bad flag, missing argument
	ExitNotFound   = 3 // no such site, cron job, or backup
	ExitInvalid    = 4 // a value was rejected
	ExitConflict   = 5 // already exists, busy, changed meanwhile, or edited by hand
	ExitNginx      = 6 // nginx refused the config; nothing was changed
	ExitPermission = 7 // not root, or not inside the container
)

type command struct {
	name    string // words separated by spaces, e.g. "site create"
	args    string // positional arguments for the usage line
	summary string
	detail  string
	mutates bool
	run     func(c *call) (output, error)
	// flags declares the command's own flags.
	flags func(c *call)
	// minArgs and maxArgs bound the positional arguments.
	minArgs, maxArgs int
}

// output is what a command returns: data for --json and a text rendering.
type output struct {
	data any
	text func(w io.Writer)
	// exit overrides ExitOK for a command that ran but found problems.
	exit int
}

// call is one invocation.
type call struct {
	ctx    context.Context
	cfg    config.Config
	fs     *flag.FlagSet
	args   []string
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	json   bool
	dryRun bool
	// warnings collects notes about a change that worked.
	warnings []string
	svc      *services
	str      map[string]*string
	boolean  map[string]*bool
}

func (c *call) stringFlag(name, usage string) { c.str[name] = c.fs.String(name, "", usage) }
func (c *call) boolFlag(name, usage string)   { c.boolean[name] = c.fs.Bool(name, false, usage) }
func (c *call) on(name string) bool           { return *c.boolean[name] }

// set returns the flag's value when it was given, else nil.
func (c *call) set(name string) *string {
	var out *string
	c.fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			out = c.str[name]
		}
	})
	return out
}

func (c *call) value(name string) string { return *c.str[name] }

func (c *call) warn(format string, args ...any) {
	c.warnings = append(c.warnings, fmt.Sprintf(format, args...))
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return &usageError{fmt.Sprintf(format, args...)} }

// Handles reports whether word starts a command of this package.
func Handles(word string) bool {
	for _, cmd := range commands() {
		if strings.Fields(cmd.name)[0] == word {
			return true
		}
	}
	return word == "help" || word == "--help" || word == "-h"
}

// Main runs the command line and returns the exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, config.Load(), args, stdin, stdout, stderr)
}

func run(ctx context.Context, cfg config.Config, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := &call{ctx: ctx, cfg: cfg, stdin: stdin, stdout: stdout, stderr: stderr, str: map[string]*string{}, boolean: map[string]*bool{}}
	// Found early so even a usage error comes out as JSON when asked for.
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--json" || a == "-json" {
			c.json = true
		}
	}
	if len(args) == 0 {
		printOverview(stderr)
		return ExitUsage
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		return c.help(args[1:])
	}
	cmd, rest := match(args)
	if cmd == nil {
		return c.fail(usagef("unknown command %q, see: gosite help %s", strings.Join(leadingWords(args), " "), args[0]))
	}

	c.fs = flag.NewFlagSet(cmd.name, flag.ContinueOnError)
	c.fs.SetOutput(io.Discard)
	c.fs.BoolVar(&c.json, "json", c.json, "print one JSON document")
	if cmd.mutates {
		c.fs.BoolVar(&c.dryRun, "dry-run", false, "check and show the change without making it")
	}
	if cmd.flags != nil {
		cmd.flags(c)
	}
	var err error
	if c.args, err = parseMixed(c.fs, rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommand(stdout, *cmd, c.fs)
			return ExitOK
		}
		return c.fail(usagef("%v, see: gosite help %s", err, cmd.name))
	}
	if len(c.args) < cmd.minArgs || len(c.args) > cmd.maxArgs {
		return c.fail(usagef("usage: gosite %s %s", cmd.name, cmd.args))
	}

	out, err := cmd.run(c)
	if c.svc != nil {
		if cmd.mutates && !c.dryRun {
			c.svc.record(c.ctx, *cmd, c.args, err)
		}
		c.svc.close()
	}
	if err != nil {
		return c.fail(err)
	}
	if c.json {
		_ = writeJSON(stdout, struct {
			OK       bool     `json:"ok"`
			DryRun   bool     `json:"dry_run,omitempty"`
			Data     any      `json:"data"`
			Warnings []string `json:"warnings,omitempty"`
		}{out.exit == ExitOK, c.dryRun, out.data, c.warnings})
		return out.exit
	}
	if out.text != nil {
		out.text(stdout)
	}
	for _, w := range c.warnings {
		fmt.Fprintln(stderr, "warning:", w)
	}
	if c.dryRun {
		fmt.Fprintln(stderr, "dry run: nothing was changed")
	}
	return out.exit
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// fail prints err and returns its exit code.
func (c *call) fail(err error) int {
	code, exit, message := classify(err)
	hint := hints[code]
	if c.json {
		_ = writeJSON(c.stdout, map[string]any{"ok": false, "error": struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Hint    string `json:"hint,omitempty"`
			Exit    int    `json:"exit_code"`
		}{code, message, hint, exit}})
		return exit
	}
	fmt.Fprintln(c.stderr, "gosite:", message)
	if hint != "" {
		fmt.Fprintln(c.stderr, "hint:", hint)
	}
	return exit
}

var hints = map[string]string{
	string(apperror.CodeNginxBroken):      "run `gosite nginx test` to see the error, fix that file, or run `gosite nginx repair`",
	string(apperror.CodeConfigCustomized): "use `gosite site config get SITE` and `gosite site config set SITE --file FILE`",
	string(apperror.CodeConfigUnreadable): "use `gosite site config get SITE`, fix the line, and write it back with `gosite site config set`",
	string(apperror.CodeConfigChanged):    "read the config again and apply your edit to the new version",
	string(apperror.CodeBusy):             "wait for the other change to finish, then run the command again",
	"PERMISSION_DENIED":                   "run it as root inside the container: docker exec gosite gosite ...",
}

func classify(err error) (code string, exit int, message string) {
	var usage *usageError
	if errors.As(err, &usage) {
		return "USAGE", ExitUsage, usage.msg
	}
	if errors.Is(err, os.ErrPermission) {
		return "PERMISSION_DENIED", ExitPermission, err.Error()
	}
	appErr := apperror.From(err)
	message = appErr.Message
	if appErr.Cause != nil && !strings.Contains(message, appErr.Cause.Error()) {
		var inner *apperror.Error
		if !errors.As(appErr.Cause, &inner) {
			message += ": " + appErr.Cause.Error()
		}
	}
	switch appErr.Code {
	case apperror.CodeNotFound, apperror.CodeFileNotFound:
		exit = ExitNotFound
	case apperror.CodeValidation, apperror.CodeInvalidInput, apperror.CodeDomainInvalid, apperror.CodePathInvalid,
		apperror.CodePathIsFile, apperror.CodePathTraversal, apperror.CodeSSLInvalid, apperror.CodeCronInvalid,
		apperror.CodeConfigUnreadable:
		exit = ExitInvalid
	case apperror.CodeConflict, apperror.CodePathDuplicate, apperror.CodeBusy, apperror.CodeConfigChanged,
		apperror.CodeConfigCustomized:
		exit = ExitConflict
	case apperror.CodeNginxTestFailed, apperror.CodeNginxReloadFailed, apperror.CodeNginxBroken:
		exit = ExitNginx
	default:
		exit = ExitError
	}
	return string(appErr.Code), exit, message
}

func leadingWords(args []string) []string {
	n := 0
	for n < len(args) && n < 3 && !strings.HasPrefix(args[n], "-") {
		n++
	}
	return args[:n]
}

// match finds the command with the most matching words.
func match(args []string) (*command, []string) {
	var best *command
	bestLen := 0
	for _, cmd := range commands() {
		words := strings.Fields(cmd.name)
		if len(words) <= bestLen || len(args) < len(words) {
			continue
		}
		ok := true
		for i, w := range words {
			ok = ok && args[i] == w
		}
		if ok {
			best, bestLen = &cmd, len(words)
		}
	}
	return best, args[bestLen:]
}

// parseMixed parses flags wherever they appear, so `site show x --json` and
// `site show --json x` both work. Everything after -- is positional.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var out []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return append(out, tail...), nil
		}
		out = append(out, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func table(w io.Writer, header string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, strings.ReplaceAll(header, "|", "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

func (c *call) help(args []string) int {
	words := []string{}
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	prefix := strings.Join(words, " ")
	var hits []command
	for _, cmd := range commands() {
		if prefix == "" || cmd.name == prefix || strings.HasPrefix(cmd.name, prefix+" ") {
			hits = append(hits, cmd)
		}
	}
	if len(hits) == 0 {
		return c.fail(usagef("no help for %q", prefix))
	}
	if c.json {
		type flagDoc struct {
			Name  string `json:"name"`
			Usage string `json:"usage"`
			Bool  bool   `json:"bool"`
		}
		type commandDoc struct {
			Name    string    `json:"name"`
			Usage   string    `json:"usage"`
			Summary string    `json:"summary"`
			Detail  string    `json:"detail,omitempty"`
			Changes bool      `json:"changes"`
			Flags   []flagDoc `json:"flags"`
		}
		docs := []commandDoc{}
		for _, cmd := range hits {
			d := commandDoc{Name: cmd.name, Usage: usageLine(cmd), Summary: cmd.summary, Detail: cmd.detail, Changes: cmd.mutates, Flags: []flagDoc{}}
			flagSet(cmd).VisitAll(func(f *flag.Flag) {
				b, ok := f.Value.(interface{ IsBoolFlag() bool })
				d.Flags = append(d.Flags, flagDoc{Name: "--" + f.Name, Usage: f.Usage, Bool: ok && b.IsBoolFlag()})
			})
			docs = append(docs, d)
		}
		_ = writeJSON(c.stdout, map[string]any{"ok": true, "data": map[string]any{"commands": docs, "exit_codes": exitCodes}})
		return ExitOK
	}
	switch {
	case prefix == "":
		printOverview(c.stdout)
	case len(hits) == 1:
		printCommand(c.stdout, hits[0], flagSet(hits[0]))
	default:
		for _, cmd := range hits {
			fmt.Fprintf(c.stdout, "%s\n    %s\n", usageLine(cmd), cmd.summary)
		}
	}
	return ExitOK
}

var exitCodes = map[string]string{
	"0": "ok",
	"1": "failed for another reason, or doctor found an error",
	"2": "wrong usage",
	"3": "not found",
	"4": "a value was rejected",
	"5": "conflict: already exists, busy, changed meanwhile, or edited by hand",
	"6": "nginx refused the config, nothing was changed",
	"7": "not root or not inside the container",
}

// flagSet returns the flags of a command for documentation.
func flagSet(cmd command) *flag.FlagSet {
	c := &call{fs: flag.NewFlagSet(cmd.name, flag.ContinueOnError), str: map[string]*string{}, boolean: map[string]*bool{}}
	c.fs.Bool("json", false, "print one JSON document")
	if cmd.mutates {
		c.fs.Bool("dry-run", false, "check and show the change without making it")
	}
	if cmd.flags != nil {
		cmd.flags(c)
	}
	return c.fs
}

func usageLine(cmd command) string {
	return strings.TrimSpace("gosite " + cmd.name + " " + cmd.args)
}

func printCommand(w io.Writer, cmd command, fs *flag.FlagSet) {
	fmt.Fprintf(w, "%s\n\n%s\n", usageLine(cmd), cmd.summary)
	if cmd.detail != "" {
		fmt.Fprintf(w, "\n%s\n", cmd.detail)
	}
	fmt.Fprintln(w, "\nFlags:")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fs.VisitAll(func(f *flag.Flag) {
		name := "--" + f.Name
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
			name += " VALUE"
		}
		fmt.Fprintf(tw, "  %s\t%s\n", name, f.Usage)
	})
	_ = tw.Flush()
}

func printOverview(w io.Writer) {
	fmt.Fprint(w, `gosite manages the websites, nginx, SSL, and cron jobs of this server.

Usage:
  gosite COMMAND [arguments] [--json] [--dry-run]

`)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	group := ""
	for _, cmd := range commands() {
		if g := strings.Fields(cmd.name)[0]; g != group {
			if group != "" {
				fmt.Fprintln(tw, "  \t")
			}
			group = g
		}
		fmt.Fprintf(tw, "  %s\t%s\n", strings.TrimSpace(cmd.name+" "+cmd.args), cmd.summary)
	}
	fmt.Fprint(tw, `  	
  serve	Start the panel and API server
  init	Prepare storage on first boot
  migrate	Apply database migrations
  plugin list|resolve|install|catalog	Manage plugins
`)
	_ = tw.Flush()
	fmt.Fprint(w, `
SITE is a domain, an alias, a config file name, or a numeric id.
Details of one command: gosite help site create
Everything as JSON, for scripts and agents: gosite help --json
`)
}

package cli

import (
	"fmt"
	"io"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/linediff"
)

func say(data any, format string, args ...any) output {
	return output{data: data, text: func(w io.Writer) { fmt.Fprintf(w, format+"\n", args...) }}
}

func nginxTest(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	if err := s.nginx.Test(c.ctx); err != nil {
		return output{}, err
	}
	return say(map[string]bool{"valid": true}, "nginx config is valid"), nil
}

func nginxReload(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	if c.dryRun {
		return nginxTest(c)
	}
	if err := s.nginx.ReloadStrict(c.ctx); err != nil {
		return output{}, err
	}
	return say(map[string]bool{"reloaded": true}, "nginx reloaded"), nil
}

func nginxRepair(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	if c.dryRun {
		// The repair loop edits files as it goes, so a dry run can only show
		// what it would start with.
		return nginxTest(c)
	}
	actions, err := s.nginx.Repair(c.ctx)
	for _, a := range actions {
		if err != nil {
			c.warn("changed %s:%d %s: %s", a.File, a.Line, a.Reason, a.Fix)
			fmt.Fprintf(c.stderr, "changed %s:%d %s: %s\n", a.File, a.Line, a.Reason, a.Fix)
		}
	}
	if err != nil {
		return output{}, err
	}
	if actions == nil {
		actions = []nginx.RepairAction{}
	}
	return output{data: map[string]any{"repairs": actions}, text: func(w io.Writer) {
		for _, a := range actions {
			fmt.Fprintf(w, "%s:%d %s: %s\n", a.File, a.Line, a.Reason, a.Fix)
		}
		fmt.Fprintf(w, "nginx config is valid, %d fixes applied\n", len(actions))
	}}, nil
}

func (c *call) mainConfig() (get func() (string, error), set func(string) error, err error) {
	s, err := c.open(false)
	if err != nil {
		return nil, nil, err
	}
	switch c.args[0] {
	case "global":
		return s.nginx.ReadGlobalConfig, func(v string) error {
			if c.dryRun {
				return s.nginx.TestRawConfig(c.ctx, v)
			}
			return s.nginx.UpdateGlobalConfig(c.ctx, v)
		}, nil
	case "default":
		return s.nginx.ReadDefaultConfig, func(v string) error {
			if c.dryRun {
				return s.nginx.TestDefaultConfig(c.ctx, v)
			}
			return s.nginx.UpdateDefaultConfig(c.ctx, v)
		}, nil
	}
	return nil, nil, usagef("choose global or default")
}

func nginxConfigGet(c *call) (output, error) {
	get, _, err := c.mainConfig()
	if err != nil {
		return output{}, err
	}
	content, err := get()
	if err != nil {
		return output{}, err
	}
	return output{data: map[string]string{"config": content, "hash": nginx.Hash(content)}, text: func(w io.Writer) { fmt.Fprint(w, content) }}, nil
}

func nginxConfigSet(c *call) (output, error) {
	content, err := c.readFile("file")
	if err != nil {
		return output{}, err
	}
	get, set, err := c.mainConfig()
	if err != nil {
		return output{}, err
	}
	before, _ := get()
	if err := set(content); err != nil {
		return output{}, err
	}
	d := linediff.Diff(before, content)
	return output{data: map[string]any{"changed": d != "", "reloaded": !c.dryRun, "diff": d}, text: func(w io.Writer) {
		fmt.Fprintf(w, "updated %s config\n%s", c.args[0], d)
	}}, nil
}

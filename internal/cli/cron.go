package cli

import (
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/cron"
)

type cronDoc struct {
	ID      int64      `json:"id"`
	Name    string     `json:"name"`
	Every   string     `json:"every"`
	Command string     `json:"command"`
	LastRun *time.Time `json:"last_run"`
}

func newCronDoc(j sqlite.CronJob) cronDoc {
	return cronDoc{ID: j.ID, Name: j.Name, Every: j.RunEvery, Command: j.Payload, LastRun: j.ExecutedAt}
}

func cronList(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	jobs, err := s.cron.List(c.ctx)
	if err != nil {
		return output{}, err
	}
	docs := make([]cronDoc, len(jobs))
	rows := make([][]string, len(jobs))
	for i, j := range jobs {
		docs[i] = newCronDoc(j)
		last := "never"
		if j.ExecutedAt != nil {
			last = j.ExecutedAt.Local().Format(time.DateTime)
		}
		rows[i] = []string{strconv.FormatInt(j.ID, 10), j.Name, j.RunEvery, last, strings.ReplaceAll(j.Payload, "\n", " ")}
	}
	return output{data: map[string]any{"cronjobs": docs}, text: func(w io.Writer) {
		table(w, "ID|NAME|EVERY|LAST RUN|COMMAND", rows)
	}}, nil
}

func cronAdd(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	in := cron.CreateInput{Name: c.value("name"), Payload: c.value("command"), RunEvery: c.value("every")}
	if c.dryRun {
		if err := in.Validate(); err != nil {
			return output{}, err
		}
		return say(cronDoc{Name: in.Name, Every: in.RunEvery, Command: in.Payload}, "would add %s", in.Name), nil
	}
	j, err := s.cron.Create(c.ctx, in)
	if err != nil {
		return output{}, err
	}
	return say(newCronDoc(j), "added cron job %d", j.ID), nil
}

func (c *call) cronJob() (*services, sqlite.CronJob, error) {
	id, err := strconv.ParseInt(c.args[0], 10, 64)
	if err != nil {
		return nil, sqlite.CronJob{}, usagef("ID must be a number from `gosite cron list`")
	}
	s, err := c.open(false)
	if err != nil {
		return nil, sqlite.CronJob{}, err
	}
	j, err := s.cron.Get(c.ctx, id)
	return s, j, err
}

func cronUpdate(c *call) (output, error) {
	name, every, command := c.set("name"), c.set("every"), c.set("command")
	if name == nil && every == nil && command == nil {
		return output{}, usagef("nothing to change, give at least one of --name --every --command")
	}
	s, j, err := c.cronJob()
	if err != nil {
		return output{}, err
	}
	in := cron.CreateInput{Name: j.Name, Payload: j.Payload, RunEvery: j.RunEvery}
	if name != nil {
		in.Name = *name
	}
	if every != nil {
		in.RunEvery = *every
	}
	if command != nil {
		in.Payload = *command
	}
	if c.dryRun {
		if err := in.Validate(); err != nil {
			return output{}, err
		}
		return say(cronDoc{ID: j.ID, Name: in.Name, Every: in.RunEvery, Command: in.Payload}, "would update cron job %d", j.ID), nil
	}
	if j, err = s.cron.Update(c.ctx, j.ID, in); err != nil {
		return output{}, err
	}
	return say(newCronDoc(j), "updated cron job %d", j.ID), nil
}

func cronDelete(c *call) (output, error) {
	s, j, err := c.cronJob()
	if err != nil {
		return output{}, err
	}
	if !c.dryRun {
		if err := s.cron.Delete(c.ctx, j.ID); err != nil {
			return output{}, err
		}
	}
	return say(newCronDoc(j), "deleted cron job %d (%s)", j.ID, j.Name), nil
}

func cronRun(c *call) (output, error) {
	s, j, err := c.cronJob()
	if err != nil {
		return output{}, err
	}
	if c.dryRun {
		return say(newCronDoc(j), "would run: %s", j.Payload), nil
	}
	run, err := s.cron.PrepareRun(c.ctx, j.ID)
	if err != nil {
		return output{}, err
	}
	if run, err = c.runJob(s, run.ID); err != nil {
		return output{}, err
	}
	return say(map[string]any{"job_id": run.ID, "status": run.Status, "output": run.Output}, "%s finished", j.Name), nil
}

package job

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// TypeCertbot marks jobs in which certbot edits nginx config files.
const TypeCertbot = "certbot"

// Locker keeps other config changes out while a job runs. It returns the
// function that releases the lock.
type Locker func(ctx context.Context) (func(), error)

// Worker executes queued job runs and exposes SSE streaming.
type Worker struct {
	jobs   *sqlite.JobRepository
	cmd    contracts.CommandRunner
	hooks  contracts.HookBus
	queue  chan int64
	stopCh chan struct{}
	wg     sync.WaitGroup
	locks  map[string]Locker
}

// Option configures job worker dependencies.
type Option func(*Worker)

// WithHookBus dispatches job lifecycle events to plugins.
func WithHookBus(hooks contracts.HookBus) Option {
	return func(w *Worker) {
		if hooks != nil {
			w.hooks = hooks
		}
	}
}

// WithLock holds lock while a job of the given type runs.
func WithLock(jobType string, lock Locker) Option {
	return func(w *Worker) { w.locks[jobType] = lock }
}

// NewWorker returns a job worker.
func NewWorker(jobs *sqlite.JobRepository, cmd contracts.CommandRunner, buffer int, opts ...Option) *Worker {
	if buffer <= 0 {
		buffer = 32
	}
	worker := &Worker{
		jobs:   jobs,
		cmd:    cmd,
		hooks:  contracts.NoopHookBus{},
		queue:  make(chan int64, buffer),
		stopCh: make(chan struct{}),
		locks:  map[string]Locker{},
	}
	for _, opt := range opts {
		opt(worker)
	}
	return worker
}

// Start launches background workers.
func (w *Worker) Start(ctx context.Context, workers int) {
	if workers <= 0 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.loop(ctx)
		}()
	}
}

// Stop closes the worker loop and waits for in-flight jobs.
func (w *Worker) Stop() {
	close(w.stopCh)
	w.wg.Wait()
}

// Enqueue schedules a job run id.
func (w *Worker) Enqueue(id int64) {
	select {
	case w.queue <- id:
	default:
		go func() { w.queue <- id }()
	}
}

func (w *Worker) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case id := <-w.queue:
			w.Run(ctx, id, nil)
		}
	}
}

// Run executes one job to completion. onChunk, when set, receives the output
// as it arrives. The outcome is stored on the job row.
func (w *Worker) Run(ctx context.Context, id int64, onChunk func(string)) {
	// The outcome is recorded even when the run itself is cancelled.
	db := context.WithoutCancel(ctx)
	job, err := w.jobs.FindByID(db, id)
	if err != nil {
		return
	}

	command := strings.TrimSpace(job.Output)
	if command == "" {
		_ = w.jobs.Complete(db, id, sqlite.JobStatusFailed, "", "empty command")
		return
	}

	output := fmt.Sprintf("$ %s\n", command)
	if err := w.jobs.MarkRunningWithOutput(db, id, output); err != nil {
		return
	}
	if _, err := w.hooks.Dispatch(ctx, "job.before_run", map[string]any{
		"id":       job.ID,
		"job_type": job.JobType,
		"name":     job.Name,
	}); err != nil {
		_ = w.jobs.Complete(db, id, sqlite.JobStatusFailed, output, err.Error())
		return
	}

	if lock := w.locks[job.JobType]; lock != nil {
		release, err := lock(ctx)
		if err != nil {
			_ = w.jobs.Complete(db, id, sqlite.JobStatusFailed, output, err.Error())
			return
		}
		defer release()
	}

	var res contracts.CommandResult
	var runErr error
	if streaming, ok := w.cmd.(contracts.StreamingCommandRunner); ok {
		res, runErr = streaming.RunStreaming(ctx, "sh", []string{"-c", command}, func(stream, chunk string) {
			if stream == "stderr" {
				chunk = "[stderr] " + chunk
			}
			_ = w.jobs.AppendOutput(db, id, chunk)
			if onChunk != nil {
				onChunk(chunk)
			}
		})
	} else {
		res, runErr = w.cmd.Run(ctx, "sh", "-c", command)
		if strings.TrimSpace(res.Stdout) != "" {
			output += strings.TrimSpace(res.Stdout)
		}
		if res.Stderr != "" {
			if !strings.HasSuffix(output, "\n") && output != "" {
				output += "\n"
			}
			output += strings.TrimSpace(res.Stderr)
		}
	}
	if runErr != nil || res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" && runErr != nil {
			msg = runErr.Error()
		}
		if _, ok := w.cmd.(contracts.StreamingCommandRunner); ok {
			_ = w.jobs.CompleteStatus(db, id, sqlite.JobStatusFailed, msg)
		} else {
			_ = w.jobs.Complete(db, id, sqlite.JobStatusFailed, output, msg)
		}
		_, _ = w.hooks.Dispatch(ctx, "job.on_failure", map[string]any{
			"id":       job.ID,
			"job_type": job.JobType,
			"name":     job.Name,
			"error":    msg,
		})
		return
	}
	if _, ok := w.cmd.(contracts.StreamingCommandRunner); ok {
		_ = w.jobs.CompleteStatus(db, id, sqlite.JobStatusOK, "")
	} else {
		_ = w.jobs.Complete(db, id, sqlite.JobStatusOK, output, "")
	}
	_, _ = w.hooks.Dispatch(ctx, "job.after_run", map[string]any{
		"id":       job.ID,
		"job_type": job.JobType,
		"name":     job.Name,
	})
}

// StreamSSE writes job output as server-sent events until completion.
func (w *Worker) StreamSSE(ctx context.Context, rw http.ResponseWriter, jobID int64) error {
	flusher, ok := rw.(http.Flusher)
	if !ok {
		return apperror.New(apperror.CodeInternal, "streaming unsupported")
	}

	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-cache")
	rw.Header().Set("Connection", "keep-alive")
	rw.Header().Set("X-Accel-Buffering", "no")

	lastLen := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		job, err := w.jobs.FindByID(ctx, jobID)
		if err != nil {
			return apperror.Wrap(apperror.CodeNotFound, "job not found", err)
		}

		if job.Status == sqlite.JobStatusPending {
			time.Sleep(20 * time.Millisecond)
			continue
		}

		if len(job.Output) > lastLen {
			chunk := job.Output[lastLen:]
			writeSSEData(rw, chunk)
			flusher.Flush()
			lastLen = len(job.Output)
		}

		switch job.Status {
		case sqlite.JobStatusOK:
			if fresh, err := w.jobs.FindByID(ctx, jobID); err == nil && len(fresh.Output) > lastLen {
				writeSSEData(rw, fresh.Output[lastLen:])
				flusher.Flush()
				lastLen = len(fresh.Output)
			}
			fmt.Fprintf(rw, "event: done\ndata: ok\n\n")
			flusher.Flush()
			return nil
		case sqlite.JobStatusFailed, sqlite.JobStatusCancelled:
			if fresh, err := w.jobs.FindByID(ctx, jobID); err == nil && len(fresh.Output) > lastLen {
				writeSSEData(rw, fresh.Output[lastLen:])
				flusher.Flush()
				lastLen = len(fresh.Output)
			}
			msg := job.Error
			if msg == "" {
				msg = "failed"
			}
			fmt.Fprintf(rw, "event: done\ndata: %s\n\n", msg)
			flusher.Flush()
			return apperror.New(apperror.CodeJobFailed, msg)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func writeSSEData(w http.ResponseWriter, chunk string) {
	if chunk == "" {
		return
	}
	chunk = strings.ReplaceAll(chunk, "\r\n", "\n")
	chunk = strings.ReplaceAll(chunk, "\r", "\n")
	for _, line := range strings.SplitAfter(chunk, "\n") {
		line = strings.TrimSuffix(line, "\n")
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
}

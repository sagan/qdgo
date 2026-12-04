package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/sagan/qdgo/internal/cronx"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
)

const (
	defaultBaseDelay = 1 * time.Minute
	defaultMaxDelay  = 60 * time.Minute
)

type activeRunEntry struct {
	seq    uint64
	cancel context.CancelFunc
}

type Scheduler struct {
	store          *store.Store
	runner         *runner.Runner
	logger         *log.Logger
	baseDelay      time.Duration
	maxDelay       time.Duration
	nowFn          func() time.Time
	secondJitterFn func() time.Duration

	mu         sync.Mutex
	cron       *cron.Cron
	entries    map[int64]cron.EntryID
	activeSeq  uint64
	activeRuns map[int64]activeRunEntry
	ctx        context.Context
	cancel     context.CancelFunc
}

func New(st *store.Store, r *runner.Runner, logger *log.Logger) *Scheduler {
	return &Scheduler{
		store:     st,
		runner:    r,
		logger:    logger,
		baseDelay: defaultBaseDelay,
		maxDelay:  defaultMaxDelay,
		nowFn:     time.Now,
		secondJitterFn: func() time.Duration {
			return time.Duration(rand.IntN(60)) * time.Second
		},
		entries:    make(map[int64]cron.EntryID),
		activeRuns: make(map[int64]activeRunEntry),
	}
}

// Location returns the time.Location used by the cron scheduler.
func (s *Scheduler) Location() *time.Location {
	s.mu.Lock()
	c := s.cron
	s.mu.Unlock()
	if c != nil {
		return c.Location()
	}
	return time.Local
}

// Timezone returns a human-readable description of the scheduler's active timezone.
func (s *Scheduler) Timezone() string {
	loc := s.Location()
	now := time.Now
	if s.nowFn != nil {
		now = s.nowFn
	}
	return FormatTimezone(loc, now())
}

// FormatTimezone formats a location and reference time as e.g. "Asia/Shanghai (CST, UTC+08:00)" or "UTC (UTC+00:00)".
func FormatTimezone(loc *time.Location, ref time.Time) string {
	if loc == nil {
		loc = time.Local
	}
	t := ref.In(loc)
	abbr, offsetSec := t.Zone()
	sign := "+"
	if offsetSec < 0 {
		sign = "-"
		offsetSec = -offsetSec
	}
	hours := offsetSec / 3600
	mins := (offsetSec % 3600) / 60
	utcOffset := fmt.Sprintf("UTC%s%02d:%02d", sign, hours, mins)

	name := loc.String()
	if name == "" {
		name = "Local"
	}
	if abbr != "" && abbr != name && abbr != "UTC" {
		return fmt.Sprintf("%s (%s, %s)", name, abbr, utcOffset)
	}
	return fmt.Sprintf("%s (%s)", name, utcOffset)
}

func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.cron = cron.New()
	s.cron.Start()
	runCtx := s.ctx
	s.mu.Unlock()

	s.pruneLogs()
	go s.runLogPruner(runCtx)

	return s.Reload()
}

func (s *Scheduler) runLogPruner(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneLogs()
		}
	}
}

func (s *Scheduler) pruneLogs() {
	if s.store == nil {
		return
	}
	cfg, err := s.store.GetSettings()
	if err != nil {
		if s.logger != nil {
			s.logger.Printf("log pruner: load settings: %v", err)
		}
		return
	}
	if cfg.LogRetentionDays <= 0 {
		return
	}
	deleted, screenshots, err := s.store.PruneTaskLogsWithScreenshots(cfg.LogRetentionDays)
	if err != nil {
		if s.logger != nil {
			s.logger.Printf("log pruner: prune task logs: %v", err)
		}
		return
	}
	if s.runner != nil && len(screenshots) > 0 {
		s.runner.DeleteScreenshots(screenshots)
	}
	if deleted > 0 && s.logger != nil {
		s.logger.Printf("log pruner: deleted %d log(s) older than %d day(s)", deleted, cfg.LogRetentionDays)
	}
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for taskID, entry := range s.activeRuns {
		entry.cancel()
		delete(s.activeRuns, taskID)
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.cron != nil {
		s.cron.Stop()
	}
}

// CancelTask cancels any active scheduled/retry loop and all running Runner instances for taskID.
func (s *Scheduler) CancelTask(taskID int64) {
	if taskID <= 0 {
		return
	}
	s.mu.Lock()
	if entry, ok := s.activeRuns[taskID]; ok {
		entry.cancel()
		delete(s.activeRuns, taskID)
	}
	s.mu.Unlock()

	if s.runner != nil {
		s.runner.CancelTask(taskID)
	}
}

func (s *Scheduler) Reload() error {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cron == nil {
		return nil
	}

	for taskID, entryID := range s.entries {
		s.cron.Remove(entryID)
		delete(s.entries, taskID)
	}

	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		taskID := t.ID
		taskName := t.Name
		seedKey := fmt.Sprintf("%d:%s", taskID, taskName)
		resolvedExpr, err := cronx.ResolveCronExpr(t.CronExpr, seedKey, nil)
		if err != nil {
			s.logger.Printf("invalid cron %q for task #%d (%s): %v", t.CronExpr, taskID, taskName, err)
			continue
		}
		if resolvedExpr != t.CronExpr {
			s.logger.Printf("task #%d (%s) cron %q resolved to %q", taskID, taskName, t.CronExpr, resolvedExpr)
		}
		entryID, err := s.cron.AddFunc(resolvedExpr, func() {
			s.triggerScheduled(taskID, taskName, resolvedExpr)
		})
		if err != nil {
			s.logger.Printf("invalid cron %q for task #%d (%s): %v", resolvedExpr, taskID, taskName, err)
			continue
		}
		s.entries[taskID] = entryID
	}
	return nil
}

func (s *Scheduler) NextRunTimes() map[int64]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int64]time.Time, len(s.entries))
	if s.cron == nil {
		return out
	}
	for taskID, entryID := range s.entries {
		entry := s.cron.Entry(entryID)
		if !entry.Next.IsZero() {
			out[taskID] = entry.Next
		}
	}
	return out
}

func (s *Scheduler) triggerScheduled(taskID int64, taskName, expr string) {
	if s.runner != nil && s.runner.IsQueued(taskID) {
		if s.logger != nil {
			s.logger.Printf("cron skipping task #%d (%s): already queued", taskID, taskName)
		}
		return
	}

	s.mu.Lock()
	if prev, ok := s.activeRuns[taskID]; ok {
		prev.cancel()
	}
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(baseCtx)
	s.activeSeq++
	seq := s.activeSeq
	s.activeRuns[taskID] = activeRunEntry{seq: seq, cancel: runCancel}
	jitterFn := s.secondJitterFn
	s.mu.Unlock()

	defer func() {
		runCancel()
		s.mu.Lock()
		if cur, ok := s.activeRuns[taskID]; ok && cur.seq == seq {
			delete(s.activeRuns, taskID)
		}
		s.mu.Unlock()
	}()

	if jitterFn != nil {
		if jitter := jitterFn(); jitter > 0 {
			if s.logger != nil {
				s.logger.Printf("cron delaying task #%d (%s) by %s (random second offset)", taskID, taskName, jitter)
			}
			timer := time.NewTimer(jitter)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}

	if s.runner != nil && s.runner.IsQueued(taskID) {
		if s.logger != nil {
			s.logger.Printf("cron skipping task #%d (%s): already queued", taskID, taskName)
		}
		return
	}

	if s.logger != nil {
		s.logger.Printf("cron triggering task #%d (%s)", taskID, taskName)
	}
	s.runWithRetry(runCtx, taskID, expr, s.nowFn())
}

func (s *Scheduler) runWithRetry(ctx context.Context, taskID int64, cronExpr string, runStart time.Time) {
	sched, err := cron.ParseStandard(cronExpr)
	var nextCronTime time.Time
	if err == nil {
		nextCronTime = sched.Next(runStart)
	}

	logEntry, err := s.runner.RunTaskWithOptions(ctx, taskID, "cron", true)
	if err != nil {
		if errors.Is(err, runner.ErrTaskAlreadyQueued) {
			if s.logger != nil {
				s.logger.Printf("cron skipping task #%d: already queued", taskID)
			}
			return
		}
		if s.logger != nil {
			s.logger.Printf("cron task #%d error: %v", taskID, err)
		}
		return
	}

	task, taskErr := s.store.GetTask(taskID)
	if taskErr != nil {
		return
	}

	if logEntry.Status == "success" {
		s.runner.NotifyTaskResult(ctx, task, logEntry)
		return
	}

	for retryNum := 1; ; retryNum++ {
		if task.MaxRetries >= 0 && retryNum > task.MaxRetries {
			break
		}
		delay := BackoffDelay(retryNum, s.baseDelay, s.maxDelay)
		nextRetryAt := s.nowFn().Add(delay)

		// Stop retrying if the next expected retry would reach or pass the next cron tick
		if !nextCronTime.IsZero() && !nextRetryAt.Before(nextCronTime) {
			s.logger.Printf("task #%d (%s): next retry in %s would exceed next cron (%s); giving up for this cycle",
				taskID, task.Name, delay, nextCronTime.Format(time.RFC3339))
			break
		}

		s.logger.Printf("task #%d (%s) failed; scheduling retry #%d in %s",
			taskID, task.Name, retryNum, delay)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// Re-check task still exists & is enabled
		freshTask, err := s.store.GetTask(taskID)
		if err != nil || !freshTask.Enabled {
			return
		}
		task = freshTask

		logEntry, err = s.runner.RunTaskWithOptions(ctx, taskID, "retry", true)
		if err != nil {
			s.logger.Printf("retry #%d for task #%d error: %v", retryNum, taskID, err)
			return
		}
		if logEntry.Status == "success" {
			s.runner.NotifyTaskResult(ctx, task, logEntry)
			return
		}
	}

	// All retries in this cron cycle failed -> notify now
	s.runner.NotifyTaskResult(ctx, task, logEntry)
}

// BackoffDelay computes exponential backoff delay: base * 2^(retryNum-1), capped at maxDelay.
func BackoffDelay(retryNum int, base, maxDelay time.Duration) time.Duration {
	if retryNum <= 1 {
		if base > maxDelay && maxDelay > 0 {
			return maxDelay
		}
		return base
	}
	d := base
	for i := 1; i < retryNum; i++ {
		if d >= maxDelay {
			return maxDelay
		}
		if d > maxDelay/2 {
			return maxDelay
		}
		d *= 2
	}
	if maxDelay > 0 && d > maxDelay {
		return maxDelay
	}
	return d
}

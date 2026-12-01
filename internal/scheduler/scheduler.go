package scheduler

import (
	"context"
	"fmt"
	"log"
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

type Scheduler struct {
	store     *store.Store
	runner    *runner.Runner
	logger    *log.Logger
	baseDelay time.Duration
	maxDelay  time.Duration
	nowFn     func() time.Time

	mu          sync.Mutex
	cron        *cron.Cron
	entries     map[int64]cron.EntryID
	activeRuns  map[int64]context.CancelFunc
	ctx         context.Context
	cancel      context.CancelFunc
}

func New(st *store.Store, r *runner.Runner, logger *log.Logger) *Scheduler {
	return &Scheduler{
		store:      st,
		runner:     r,
		logger:     logger,
		baseDelay:  defaultBaseDelay,
		maxDelay:   defaultMaxDelay,
		nowFn:      time.Now,
		entries:    make(map[int64]cron.EntryID),
		activeRuns: make(map[int64]context.CancelFunc),
	}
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
	deleted, err := s.store.PruneTaskLogs(cfg.LogRetentionDays)
	if err != nil {
		if s.logger != nil {
			s.logger.Printf("log pruner: prune task logs: %v", err)
		}
		return
	}
	if deleted > 0 && s.logger != nil {
		s.logger.Printf("log pruner: deleted %d log(s) older than %d day(s)", deleted, cfg.LogRetentionDays)
	}
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for taskID, cancelRun := range s.activeRuns {
		cancelRun()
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
	if cancelRun, ok := s.activeRuns[taskID]; ok {
		cancelRun()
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
	for taskID, cancelRun := range s.activeRuns {
		cancelRun()
		delete(s.activeRuns, taskID)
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
	s.mu.Lock()
	if prevCancel, ok := s.activeRuns[taskID]; ok {
		prevCancel()
	}
	runCtx, runCancel := context.WithCancel(s.ctx)
	s.activeRuns[taskID] = runCancel
	s.mu.Unlock()

	defer func() {
		runCancel()
		s.mu.Lock()
		delete(s.activeRuns, taskID)
		s.mu.Unlock()
	}()

	s.logger.Printf("cron triggering task #%d (%s)", taskID, taskName)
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
		s.logger.Printf("cron task #%d error: %v", taskID, err)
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

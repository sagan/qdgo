package scheduler

import (
	"context"
	"database/sql"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
	_ "modernc.org/sqlite"
)

func TestBackoffDelay(t *testing.T) {
	base := time.Minute
	maxD := 60 * time.Minute
	cases := []struct {
		retry int
		want  time.Duration
	}{
		{1, 1 * time.Minute},
		{2, 2 * time.Minute},
		{3, 4 * time.Minute},
		{4, 8 * time.Minute},
		{5, 16 * time.Minute},
		{6, 32 * time.Minute},
		{7, 60 * time.Minute},
		{10, 60 * time.Minute},
	}
	for _, tc := range cases {
		if got := BackoffDelay(tc.retry, base, maxD); got != tc.want {
			t.Fatalf("retry %d: got %s, want %s", tc.retry, got, tc.want)
		}
	}
}

func TestRunWithRetrySucceedsOnRetryNoFailureNotify(t *testing.T) {
	var hits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("temp error"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		URL:        targetSrv.URL,
		ProfileID:  profiles[0].ID,
		CronExpr:   "~ 8 * * *",
		MaxRetries: -1,
		Enabled:    true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := runner.NewRunner(st, notify.NewTelegramNotifier())
	sched := New(st, r, log.New(io.Discard, "", 0))
	sched.baseDelay = 10 * time.Millisecond
	sched.maxDelay = 50 * time.Millisecond

	sched.runWithRetry(context.Background(), task.ID, task.CronExpr, time.Now())

	if hits.Load() != 3 {
		t.Fatalf("expected 3 attempts (1 cron + 2 retries), got %d", hits.Load())
	}
	logs, err := st.ListTaskLogs(task.ID, 10)
	if err != nil || len(logs) != 3 {
		t.Fatalf("expected 3 logs, got %d err=%v", len(logs), err)
	}
	if logs[0].Status != "success" || logs[0].TriggeredBy != "retry" {
		t.Fatalf("expected latest log to be retry success, got %+v", logs[0])
	}
}

func TestRunWithRetryStopsAtNextCronBoundary(t *testing.T) {
	var hits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("still failing"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		URL:        targetSrv.URL,
		ProfileID:  profiles[0].ID,
		CronExpr:   "* * * * *", // next cron within <= 60s
		MaxRetries: -1,
		Enabled:    true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := runner.NewRunner(st, nil)
	sched := New(st, r, log.New(io.Discard, "", 0))
	sched.secondJitterFn = nil
	// Base delay of 2m is already >= next cron (1m away), so 0 retries should run
	sched.baseDelay = 2 * time.Minute
	sched.maxDelay = 60 * time.Minute

	sched.runWithRetry(context.Background(), task.ID, task.CronExpr, time.Now())

	if hits.Load() != 1 {
		t.Fatalf("expected 1 attempt when next retry exceeds next cron, got %d", hits.Load())
	}
}

func TestCancelTaskStopsRetryAndRunner(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer targetSrv.Close()
	defer close(release)

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:           "sched-cancel",
		URL:            targetSrv.URL,
		ProfileID:      profiles[0].ID,
		CronExpr:       "~ 8 * * *",
		TimeoutSeconds: 30,
		Enabled:        true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := runner.NewRunner(st, nil)
	sched := New(st, r, log.New(io.Discard, "", 0))
	sched.secondJitterFn = nil
	if err := sched.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sched.Stop()

	done := make(chan struct{})
	go func() {
		sched.triggerScheduled(task.ID, task.Name, "0 8 * * *")
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for scheduled task to start")
	}

	sched.CancelTask(task.ID)

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("scheduled task did not stop after CancelTask")
	}
}

func TestSchedulerSecondJitterAndSkipWhenAlreadyQueued(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var hits atomic.Int32

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		started <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	profiles, _ := st.ListProfiles()

	taskBlocker := store.Task{
		Name:      "blocker",
		URL:       targetSrv.URL,
		ProfileID: profiles[0].ID,
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	taskTarget := store.Task{
		Name:      "queued-target",
		URL:       targetSrv.URL,
		ProfileID: profiles[0].ID,
		CronExpr:  "* * * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(&taskBlocker); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTask(&taskTarget); err != nil {
		t.Fatal(err)
	}

	r := runner.NewRunner(st, nil)
	r.SetMaxConcurrency(1)

	sched := New(st, r, log.New(io.Discard, "", 0))
	var jitterCalled atomic.Int32
	sched.secondJitterFn = func() time.Duration {
		jitterCalled.Add(1)
		return 25 * time.Millisecond
	}
	if err := sched.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sched.Stop()

	// Occupy the single runner slot with blocker
	blockerDone := make(chan struct{})
	go func() {
		_, _ = r.RunTask(context.Background(), taskBlocker.ID, "manual")
		close(blockerDone)
	}()
	<-started

	// First cron trigger for taskTarget: waits jitter (25ms), then enters queue and waits
	firstDone := make(chan struct{})
	go func() {
		sched.triggerScheduled(taskTarget.ID, taskTarget.Name, "* * * * *")
		close(firstDone)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !r.IsQueued(taskTarget.ID) {
		time.Sleep(5 * time.Millisecond)
	}
	if !r.IsQueued(taskTarget.ID) {
		t.Fatalf("expected taskTarget to be queued")
	}
	if jitterCalled.Load() != 1 {
		t.Fatalf("expected jitter to be applied once, got %d", jitterCalled.Load())
	}

	// Second cron trigger while taskTarget is STILL in the queue:
	// must keep existing queued item and skip/cancel the new trigger immediately.
	sched.triggerScheduled(taskTarget.ID, taskTarget.Name, "* * * * *")
	if !r.IsQueued(taskTarget.ID) {
		t.Fatalf("expected taskTarget to remain queued")
	}
	if q := r.QueueStatus(); q.Pending != 1 {
		t.Fatalf("expected pending=1 (no duplicate), got %+v", q)
	}

	close(release)
	<-blockerDone
	<-firstDone

	if hits.Load() != 2 {
		t.Fatalf("expected 2 total HTTP hits (1 blocker + 1 target), got %d", hits.Load())
	}
}

func TestReloadDoesNotCancelActiveRuns(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var cancelled atomic.Bool
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			cancelled.Store(true)
			return
		case <-release:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	taskA := store.Task{
		Name:           "task-a",
		URL:            targetSrv.URL,
		ProfileID:      profiles[0].ID,
		CronExpr:       "~ 8 * * *",
		TimeoutSeconds: 30,
		Enabled:        true,
	}
	taskB := store.Task{
		Name:           "task-b",
		URL:            targetSrv.URL,
		ProfileID:      profiles[0].ID,
		CronExpr:       "~ 9 * * *",
		TimeoutSeconds: 30,
		Enabled:        true,
	}
	if err := st.CreateTask(&taskA); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTask(&taskB); err != nil {
		t.Fatal(err)
	}

	r := runner.NewRunner(st, nil)
	sched := New(st, r, log.New(io.Discard, "", 0))
	sched.secondJitterFn = nil
	if err := sched.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sched.Stop()

	done := make(chan struct{})
	go func() {
		sched.triggerScheduled(taskB.ID, taskB.Name, "0 9 * * *")
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for taskB to start")
	}

	// Simulate editing taskA and reloading scheduler
	taskA.Name = "task-a-edited"
	if err := st.UpdateTask(&taskA); err != nil {
		t.Fatal(err)
	}
	if err := sched.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	// Give any unintended cancellation a moment to propagate, then release taskB
	time.Sleep(50 * time.Millisecond)
	close(release)

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for taskB to finish")
	}

	if cancelled.Load() {
		t.Fatalf("expected taskB not to be cancelled by Reload")
	}
	logs, err := st.ListTaskLogs(taskB.ID, 5)
	if err != nil || len(logs) != 1 {
		t.Fatalf("expected 1 log for taskB, got %d err=%v", len(logs), err)
	}
	if logs[0].Status != "success" {
		t.Fatalf("expected taskB status=success, got %+v", logs[0])
	}
}

func TestPruneLogsDeletesExpiredScreenshots(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "qdgo.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	cfg.LogRetentionDays = 7
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	profiles, _ := st.ListProfiles()
	task := store.Task{
		Name:      "disabled-task",
		URL:       "https://example.com",
		ProfileID: profiles[0].ID,
		CronExpr:  "0 8 * * *",
		Enabled:   false,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	r := runner.NewRunner(st, nil)
	oldShot := "task_old.png"
	recentShot := "task_recent.png"
	oldPath := r.ScreenshotFilePath(oldShot)
	recentPath := r.ScreenshotFilePath(recentShot)
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(oldPath, []byte("old-png"), 0o644); err != nil {
		t.Fatalf("WriteFile old: %v", err)
	}
	if err := os.WriteFile(recentPath, []byte("recent-png"), 0o644); err != nil {
		t.Fatalf("WriteFile recent: %v", err)
	}

	oldLog := store.TaskLog{TaskID: task.ID, Status: "success", TriggeredBy: "cron", Screenshot: oldShot}
	recentLog := store.TaskLog{TaskID: task.ID, Status: "success", TriggeredBy: "cron", Screenshot: recentShot}
	if err := st.InsertTaskLog(&oldLog); err != nil {
		t.Fatalf("InsertTaskLog old: %v", err)
	}
	if err := st.InsertTaskLog(&recentLog); err != nil {
		t.Fatalf("InsertTaskLog recent: %v", err)
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := rawDB.Exec(`UPDATE task_logs SET created_at = ? WHERE id = ?`, time.Now().UTC().AddDate(0, 0, -10), oldLog.ID); err != nil {
		rawDB.Close()
		t.Fatalf("backdate log: %v", err)
	}
	rawDB.Close()

	sched := New(st, r, log.New(io.Discard, "", 0))
	sched.pruneLogs()

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired screenshot %s to be deleted, stat err=%v", oldPath, err)
	}
	if _, err := os.Stat(recentPath); err != nil {
		t.Fatalf("expected recent screenshot %s to remain, stat err=%v", recentPath, err)
	}
}

func TestFormatTimezoneAndSchedulerTimezone(t *testing.T) {
	ref := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)

	if got := FormatTimezone(time.UTC, ref); got != "UTC (UTC+00:00)" {
		t.Fatalf("expected UTC (UTC+00:00), got %q", got)
	}

	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	if got := FormatTimezone(shanghai, ref); got != "Asia/Shanghai (UTC+08:00)" {
		t.Fatalf("expected Asia/Shanghai (UTC+08:00), got %q", got)
	}

	est := time.FixedZone("America/New_York", -5*3600)
	if got := FormatTimezone(est, ref); got != "America/New_York (UTC-05:00)" {
		t.Fatalf("expected America/New_York (UTC-05:00), got %q", got)
	}

	sched := New(nil, nil, log.New(io.Discard, "", 0))
	if tz := sched.Timezone(); tz == "" {
		t.Fatal("expected non-empty scheduler timezone")
	}
}

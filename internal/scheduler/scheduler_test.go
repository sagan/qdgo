package scheduler

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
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

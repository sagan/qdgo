package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagan/qdgo/internal/auth"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
)

func TestBatchRunQueueBoundedConcurrencyAndDedup(t *testing.T) {
	var current atomic.Int32
	var maxSeen atomic.Int32
	var ranCount atomic.Int32
	var mu sync.Mutex
	ranIDs := make([]int64, 0, 10)

	q := NewBatchRunQueue(2, func(ctx context.Context, taskID int64) {
		c := current.Add(1)
		for {
			prev := maxSeen.Load()
			if c <= prev || maxSeen.CompareAndSwap(prev, c) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		mu.Lock()
		ranIDs = append(ranIDs, taskID)
		mu.Unlock()
		ranCount.Add(1)
		current.Add(-1)
	})
	defer q.Close()

	queued, st := q.Enqueue([]int64{1, 2, 2, 3, 4, 5, 0, -1})
	if queued != 5 {
		t.Fatalf("expected 5 queued, got %d (status=%+v)", queued, st)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s := q.Status()
		if s.Pending == 0 && s.Running == 0 && ranCount.Load() == 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if ranCount.Load() != 5 {
		t.Fatalf("expected 5 tasks executed, got %d", ranCount.Load())
	}
	if maxSeen.Load() > 2 {
		t.Fatalf("expected max concurrency <= 2, got %d", maxSeen.Load())
	}
	if len(ranIDs) != 5 {
		t.Fatalf("expected 5 ran IDs, got %v", ranIDs)
	}
}

func TestSavedFiltersAndBatchRunAPI(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	authMgr, _, err := auth.NewManager(st)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := authMgr.SetAdminToken("test-token"); err != nil {
		t.Fatalf("SetAdminToken: %v", err)
	}

	notifier := notify.NewTelegramNotifier()
	taskRunner := runner.NewRunner(st, notifier)
	srv := NewServer(st, authMgr, taskRunner, nil, notifier, nil, "test")
	defer srv.batchQueue.Close()
	handler := srv.Handler()

	// Create saved filter
	body := bytes.NewBufferString(`{"name":"Failed","query_string":"?status=failed&sort=name&order=desc"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/saved-filters", body)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/saved-filters status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created store.SavedFilter
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.ID == 0 || created.QueryString != "status=failed&sort=name&order=desc" {
		t.Fatalf("unexpected created saved filter: %+v", created)
	}

	// List saved filters
	req = httptest.NewRequest(http.MethodGet, "/api/v1/saved-filters", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/saved-filters status=%d", rec.Code)
	}
	var list []store.SavedFilter
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("expected 1 saved filter, got %+v err=%v", list, err)
	}

	// Delete saved filter
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/saved-filters/1", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/saved-filters/1 status=%d", rec.Code)
	}

	// Batch run empty -> 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/run-batch", bytes.NewBufferString(`{"task_ids":[]}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty task_ids, got %d", rec.Code)
	}

	// Batch run status -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/tasks/run-batch", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tasks/run-batch status=%d", rec.Code)
	}

	// Create profile + task for batch update test
	prof := &store.Profile{Name: "default"}
	if err := st.CreateProfile(prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	task := &store.Task{
		Name:      "t1",
		TaskType:  "url",
		ProfileID: prof.ID,
		URL:       "https://example.com",
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Disable via batch
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(`{"task_ids":[1],"action":"disable"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch disable status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotTask, err := st.GetTask(task.ID)
	if err != nil || gotTask.Enabled {
		t.Fatalf("expected task disabled, got %+v err=%v", gotTask, err)
	}

	// Add tag via batch
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(`{"task_ids":[1],"action":"add_tag","tag":"vip"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch add_tag status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotTask, err = st.GetTask(task.ID)
	if err != nil || len(gotTask.Tags) != 1 || gotTask.Tags[0] != "vip" {
		t.Fatalf("expected tag vip, got %+v err=%v", gotTask.Tags, err)
	}

	// Remove tag via batch
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(`{"task_ids":[1],"action":"remove_tag","tag":"vip"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch remove_tag status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotTask, err = st.GetTask(task.ID)
	if err != nil || len(gotTask.Tags) != 0 {
		t.Fatalf("expected empty tags, got %+v err=%v", gotTask.Tags, err)
	}

	// Auth settings reset requires valid current_admin_token
	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/auth", bytes.NewBufferString(`{"generate_mcp_token":true,"current_admin_token":"wrong"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong current_admin_token, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/auth", bytes.NewBufferString(`{"generate_mcp_token":true,"current_admin_token":"test-token"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid current_admin_token, got %d body=%s", rec.Code, rec.Body.String())
	}
}

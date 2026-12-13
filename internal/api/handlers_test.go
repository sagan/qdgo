package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagan/qdgo/internal/auth"
	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/scheduler"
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

	// Set profile via batch
	profile2 := &store.Profile{Name: "p2"}
	if err := st.CreateProfile(profile2); err != nil {
		t.Fatalf("CreateProfile p2 failed: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(fmt.Sprintf(`{"task_ids":[%d],"action":"set_profile","profile_id":%d}`, task.ID, profile2.ID)))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch set_profile status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotTask, err = st.GetTask(task.ID)
	if err != nil || gotTask.ProfileID != profile2.ID {
		t.Fatalf("expected profile_id=%d, got %d err=%v", profile2.ID, gotTask.ProfileID, err)
	}

	// Set profile with invalid profile_id returns 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(fmt.Sprintf(`{"task_ids":[%d],"action":"set_profile","profile_id":99999}`, task.ID)))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid profile_id, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Restore original profile so subsequent profile-in-use deletion test still applies
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(fmt.Sprintf(`{"task_ids":[%d],"action":"set_profile","profile_id":%d}`, task.ID, prof.ID)))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch restore profile status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Set cron via batch
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(fmt.Sprintf(`{"task_ids":[%d],"action":"set_cron","cron_expr":"H 9 * * *"}`, task.ID)))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tasks/batch set_cron status=%d body=%s", rec.Code, rec.Body.String())
	}
	gotTask, err = st.GetTask(task.ID)
	if err != nil || gotTask.CronExpr != "H 9 * * *" {
		t.Fatalf("expected cron_expr='H 9 * * *', got %q err=%v", gotTask.CronExpr, err)
	}

	// Set cron with invalid cron_expr returns 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(fmt.Sprintf(`{"task_ids":[%d],"action":"set_cron","cron_expr":"invalid-cron"}`, task.ID)))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid cron_expr, got %d body=%s", rec.Code, rec.Body.String())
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

	// Deleting a profile in use by a task must be rejected with 409 Conflict
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/profiles/%d", prof.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting profile in use, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Delete the task, then deleting the profile should succeed with 200 OK
	if err := st.DeleteTask(task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/profiles/%d", prof.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when deleting unused profile, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Deleting cookie source or env referenced by a profile must return 409 Conflict
	cs := &store.CookieSource{Name: "cs-in-use", Type: "cookie_store"}
	if err := st.CreateCookieSource(cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	env := &store.Env{Name: "env-in-use", Vars: map[string]string{"A": "1"}}
	if err := st.CreateEnv(env); err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}
	prof2 := &store.Profile{Name: "p-ref", DefaultCookieSourceID: &cs.ID, EnvID: &env.ID}
	if err := st.CreateProfile(prof2); err != nil {
		t.Fatalf("CreateProfile prof2: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/cookies/%d", cs.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting cookie source in use, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/envs/%d", env.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting env in use, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Unlink prof2, then deleting cookie source and env should succeed
	prof2.DefaultCookieSourceID = nil
	prof2.EnvID = nil
	if err := st.UpdateProfile(prof2); err != nil {
		t.Fatalf("UpdateProfile prof2: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/cookies/%d", cs.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when deleting unused cookie source, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/envs/%d", env.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when deleting unused env, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Deleting assertion referenced by a task must return 409 Conflict
	as := &store.Assertion{Name: "as-in-use", StatusCodes: "200"}
	if err := st.CreateAssertion(as); err != nil {
		t.Fatalf("CreateAssertion: %v", err)
	}
	task2 := &store.Task{
		Name:        "t-as",
		TaskType:    "url",
		ProfileID:   prof2.ID,
		AssertionID: &as.ID,
		URL:         "https://example.com",
		CronExpr:    "0 8 * * *",
		Enabled:     true,
	}
	if err := st.CreateTask(task2); err != nil {
		t.Fatalf("CreateTask task2: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/assertions/%d", as.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting assertion in use, got %d body=%s", rec.Code, rec.Body.String())
	}

	task2.AssertionID = nil
	if err := st.UpdateTask(task2); err != nil {
		t.Fatalf("UpdateTask task2: %v", err)
	}
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/assertions/%d", as.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when deleting unused assertion, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Templates API CRUD + 409 Conflict when in use
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates", bytes.NewBufferString(`{"name":"tpl1","type":"js","script":"return 0;","note":"n1"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/templates status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tpl store.Template
	if err := json.Unmarshal(rec.Body.Bytes(), &tpl); err != nil || tpl.ID == 0 {
		t.Fatalf("unmarshal template: %+v err=%v", tpl, err)
	}

	// Duplicate template name on POST returns 409 with existing template metadata, allowing overwrite via PUT preserving ID.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates", bytes.NewBufferString(`{"name":"tpl1","type":"js","script":"return 1;","note":"n2"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST duplicate /api/v1/templates status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dupResp struct {
		Code       string         `json:"code"`
		ExistingID int64          `json:"existing_id"`
		Existing   store.Template `json:"existing"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dupResp); err != nil {
		t.Fatalf("unmarshal duplicate response: %v", err)
	}
	if dupResp.Code != "duplicate_name" || dupResp.ExistingID != tpl.ID || dupResp.Existing.ID != tpl.ID {
		t.Fatalf("unexpected duplicate response: %+v (want existing id %d)", dupResp, tpl.ID)
	}
	overwriteBody, _ := json.Marshal(map[string]any{
		"name":         "tpl1",
		"type":         "js",
		"script":       "return 1;",
		"note":         "n2",
		"full_runtime": true,
		"updated_at":   dupResp.Existing.UpdatedAt,
	})
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/templates/%d", dupResp.Existing.ID), bytes.NewReader(overwriteBody))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT overwrite /api/v1/templates/%d status=%d body=%s", dupResp.Existing.ID, rec.Code, rec.Body.String())
	}
	var overwritten store.Template
	if err := json.Unmarshal(rec.Body.Bytes(), &overwritten); err != nil {
		t.Fatalf("unmarshal overwritten template: %v", err)
	}
	if overwritten.ID != tpl.ID || overwritten.Script != "return 1;" || overwritten.Note != "n2" || !overwritten.FullRuntime {
		t.Fatalf("unexpected overwritten template: %+v", overwritten)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/templates", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/templates status=%d", rec.Code)
	}

	task3 := &store.Task{
		Name:       "t-tpl",
		TaskType:   "js",
		TemplateID: &tpl.ID,
		ProfileID:  prof2.ID,
		CronExpr:   "0 8 * * *",
		Enabled:    true,
	}
	if err := st.CreateTask(task3); err != nil {
		t.Fatalf("CreateTask task3: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/templates/%d", tpl.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting template in use, got %d body=%s", rec.Code, rec.Body.String())
	}

	if err := st.DeleteTask(task3.ID); err != nil {
		t.Fatalf("DeleteTask task3: %v", err)
	}
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/templates/%d", tpl.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when deleting unused template, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Test POST /api/v1/templates/import-qd
	importBody := `{"source_type":"content","name":"my-qd","content":"[{\"request\":{\"method\":\"GET\",\"url\":\"{{url}}/checkin\",\"headers\":[{\"name\":\"Cookie\",\"value\":\"{{cookie}}\"}]}}]"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates/import-qd", bytes.NewBufferString(importBody))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/templates/import-qd status=%d body=%s", rec.Code, rec.Body.String())
	}
	var importRes struct {
		Name      string   `json:"name"`
		Script    string   `json:"script"`
		Variables []string `json:"variables"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &importRes); err != nil {
		t.Fatalf("unmarshal import-qd: %v", err)
	}
	if importRes.Name != "my-qd" || len(importRes.Variables) != 1 || importRes.Variables[0] != "url" {
		t.Fatalf("unexpected import-qd result: %+v", importRes)
	}

	// Test GET /api/v1/tasks/{id}/cached-cookie
	task4 := &store.Task{
		Name:        "t-cookie-view",
		TaskType:    "url",
		ProfileID:   prof2.ID,
		URL:         "https://example.com",
		CronExpr:    "0 8 * * *",
		CacheCookie: true,
		Enabled:     true,
	}
	if err := st.CreateTask(task4); err != nil {
		t.Fatalf("CreateTask task4: %v", err)
	}
	if err := st.SetTaskCookieCache(task4.ID, 42, `{"cookies":{"example.com":[{"name":"sid","value":"abc","domain":"example.com","path":"/"}]}}`); err != nil {
		t.Fatalf("SetTaskCookieCache: %v", err)
	}
	if err := st.MarkTaskCookieCacheStale(task4.ID); err != nil {
		t.Fatalf("MarkTaskCookieCacheStale: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/tasks/%d/cached-cookie", task4.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tasks/{id}/cached-cookie status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cookieResp struct {
		TaskID               int64          `json:"task_id"`
		CacheCookie          bool           `json:"cache_cookie"`
		HasCachedCookie      bool           `json:"has_cached_cookie"`
		CachedCookieSourceID int64          `json:"cached_cookie_source_id"`
		Stale                bool           `json:"stale"`
		Payload              map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cookieResp); err != nil {
		t.Fatalf("unmarshal cached-cookie: %v", err)
	}
	if cookieResp.TaskID != task4.ID || !cookieResp.CacheCookie || !cookieResp.HasCachedCookie || cookieResp.CachedCookieSourceID != 42 || !cookieResp.Stale || cookieResp.Payload == nil {
		t.Fatalf("unexpected cached-cookie response: %+v", cookieResp)
	}
}

func TestCookieSourceIncludesClientID(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	e2eKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	wantClientID, err := cloudcookie.DeriveClientID(e2eKey)
	if err != nil {
		t.Fatalf("DeriveClientID: %v", err)
	}

	cc := &store.CookieSource{
		Name:      "cloudcookie-1",
		Type:      "cloudcookie",
		ServerURL: "https://cloudcookie.example.com",
		E2EKey:    e2eKey,
	}
	if err := st.CreateCookieSource(cc); err != nil {
		t.Fatalf("CreateCookieSource cloudcookie: %v", err)
	}
	cs := &store.CookieSource{
		Name: "local-store",
		Type: "cookie_store",
	}
	if err := st.CreateCookieSource(cs); err != nil {
		t.Fatalf("CreateCookieSource cookie_store: %v", err)
	}

	srv := &Server{store: st}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/cookies", nil)
	rec := httptest.NewRecorder()
	srv.handleListCookieSources(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list cookies status=%d body=%s", rec.Code, rec.Body.String())
	}

	var items []store.CookieSource
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("unmarshal list cookies: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 cookie sources, got %d", len(items))
	}
	if items[0].ClientID != wantClientID {
		t.Fatalf("expected cloudcookie client_id %q, got %q", wantClientID, items[0].ClientID)
	}
	if items[1].ClientID != "" {
		t.Fatalf("expected empty client_id for cookie_store, got %q", items[1].ClientID)
	}
}

func TestCookieStoreMultiFormatImportAndDomainDelete(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	cs := &store.CookieSource{Name: "local-store", Type: "cookie_store"}
	if err := st.CreateCookieSource(cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	srv := &Server{store: st}
	idStr := fmt.Sprintf("%d", cs.ID)

	// 1. JSON format import
	jsonPayload := `[
		{
			"domain": "172.24.3.240",
			"expirationDate": 1797730300.501271,
			"hostOnly": true,
			"httpOnly": true,
			"name": "easy42_session",
			"path": "/",
			"sameSite": "lax",
			"secure": false,
			"session": false,
			"storeId": null,
			"value": "val1"
		},
		{
			"domain": ".example.com",
			"expirationDate": 1830566310.432868,
			"hostOnly": false,
			"httpOnly": false,
			"name": "ex_sid",
			"path": "/app",
			"secure": true,
			"session": false,
			"value": "val2"
		}
	]`
	reqBody, _ := json.Marshal(map[string]string{"content": jsonPayload})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/cookies/"+idStr+"/import", bytes.NewReader(reqBody))
	req.SetPathValue("id", idStr)
	rec := httptest.NewRecorder()
	srv.handleImportCookieStoreHeader(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("json import failed: %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal json import resp: %v", err)
	}
	if res["format"] != "json" || int(res["imported"].(float64)) != 2 {
		t.Fatalf("unexpected json import resp: %+v", res)
	}

	// 2. Netscape format import
	netscapePayload := "# Netscape HTTP Cookie File\n" +
		"# http://curl.haxx.se/rfc/cookie_spec.html\n" +
		"#HttpOnly_172.24.3.240\tFALSE\t/\tFALSE\t1797730300\tnet_cook\tnet_val\n" +
		".netscape.org\tTRUE\t/\tTRUE\t0\tlang\ten\n"
	reqBody, _ = json.Marshal(map[string]string{"content": netscapePayload})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/cookies/"+idStr+"/import", bytes.NewReader(reqBody))
	req.SetPathValue("id", idStr)
	rec = httptest.NewRecorder()
	srv.handleImportCookieStoreHeader(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("netscape import failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal netscape import resp: %v", err)
	}
	if res["format"] != "netscape" || int(res["imported"].(float64)) != 2 {
		t.Fatalf("unexpected netscape import resp: %+v", res)
	}

	// 3. Cookie Header format import (requires target)
	reqBody, _ = json.Marshal(map[string]string{
		"target":  "https://header.test/api",
		"content": "Cookie: a=1; b=2",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/cookies/"+idStr+"/import", bytes.NewReader(reqBody))
	req.SetPathValue("id", idStr)
	rec = httptest.NewRecorder()
	srv.handleImportCookieStoreHeader(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header import failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal header import resp: %v", err)
	}
	if res["format"] != "header" || int(res["imported"].(float64)) != 2 {
		t.Fatalf("unexpected header import resp: %+v", res)
	}

	// Verify total entries = 6
	entries, err := st.ListCookieStoreEntries(cs.ID)
	if err != nil {
		t.Fatalf("ListCookieStoreEntries: %v", err)
	}
	if len(entries) != 6 {
		t.Fatalf("expected 6 entries, got %d", len(entries))
	}

	// 4. Delete by domain (example.com matches .example.com)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/cookies/"+idStr+"/domains?domain=example.com", nil)
	req.SetPathValue("id", idStr)
	rec = httptest.NewRecorder()
	srv.handleDeleteCookieStoreDomain(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete domain failed: %d %s", rec.Code, rec.Body.String())
	}

	entries, err = st.ListCookieStoreEntries(cs.ID)
	if err != nil {
		t.Fatalf("ListCookieStoreEntries after delete: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("expected 5 entries after deleting example.com, got %d", len(entries))
	}
}

func TestLogsPaginationAndRetentionSettings(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	srv := &Server{store: st}

	// Default settings should expose log_retention_days = 31
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	rec := httptest.NewRecorder()
	srv.handleGetSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get settings failed: %d %s", rec.Code, rec.Body.String())
	}
	var cfg store.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if cfg.LogRetentionDays != 31 {
		t.Fatalf("expected default log_retention_days=31, got %d", cfg.LogRetentionDays)
	}

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      "api-log-test",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		URL:       "https://example.com",
		Script:    "return 0;",
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := st.InsertTaskLog(&store.TaskLog{
			TaskID:      task.ID,
			TaskName:    task.Name,
			ProfileName: profiles[0].Name,
			Status:      "success",
			HTTPStatus:  200,
			TriggeredBy: "manual",
		}); err != nil {
			t.Fatalf("InsertTaskLog: %v", err)
		}
	}

	// Paginated GET /api/v1/logs?page=2&limit=2
	req = httptest.NewRequest(http.MethodGet, "/api/v1/logs?page=2&limit=2", nil)
	rec = httptest.NewRecorder()
	srv.handleListLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list logs page failed: %d %s", rec.Code, rec.Body.String())
	}
	var pageResp struct {
		Items []store.TaskLog `json:"items"`
		Total int             `json:"total"`
		Page  int             `json:"page"`
		Limit int             `json:"limit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pageResp); err != nil {
		t.Fatalf("unmarshal pageResp: %v", err)
	}
	if pageResp.Total != 3 || pageResp.Page != 2 || pageResp.Limit != 2 || len(pageResp.Items) != 1 {
		t.Fatalf("unexpected pageResp: %+v", pageResp)
	}

	// Legacy unpaginated GET /api/v1/logs still returns array
	req = httptest.NewRequest(http.MethodGet, "/api/v1/logs?limit=2", nil)
	rec = httptest.NewRecorder()
	srv.handleListLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list logs array failed: %d %s", rec.Code, rec.Body.String())
	}
	var legacyResp []store.TaskLog
	if err := json.Unmarshal(rec.Body.Bytes(), &legacyResp); err != nil {
		t.Fatalf("unmarshal legacyResp: %v", err)
	}
	if len(legacyResp) != 2 {
		t.Fatalf("expected 2 items in legacyResp, got %d", len(legacyResp))
	}
}

func TestAPICASOptimisticLocking(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	authMgr, _, err := auth.NewManager(st)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := authMgr.SetAdminToken("test-token"); err != nil {
		t.Fatalf("SetAdminToken: %v", err)
	}
	srv := NewServer(st, authMgr, nil, nil, nil, nil, "test")
	handler := srv.Handler()

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Helper to test CAS cycle on any resource endpoint
	assertCAS := func(name, basePath, createBody string, makeUpdateBody func(updatedAt string) string, missingUpdatedAtBody string) int64 {
		t.Helper()
		rec := doReq(http.MethodPost, basePath, createBody)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s create failed: %d %s", name, rec.Code, rec.Body.String())
		}
		var created struct {
			ID        int64  `json:"id"`
			UpdatedAt string `json:"updated_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == 0 || created.UpdatedAt == "" {
			t.Fatalf("%s unmarshal create: %+v err=%v", name, created, err)
		}

		itemPath := fmt.Sprintf("%s/%d", basePath, created.ID)
		time.Sleep(2 * time.Millisecond)

		// First update with matching updated_at succeeds
		rec = doReq(http.MethodPut, itemPath, makeUpdateBody(created.UpdatedAt))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s first PUT failed: %d %s", name, rec.Code, rec.Body.String())
		}
		var updated struct {
			UpdatedAt string `json:"updated_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.UpdatedAt == "" {
			t.Fatalf("%s unmarshal update: %+v err=%v", name, updated, err)
		}

		// Second update with stale updated_at fails with 409 Conflict
		rec = doReq(http.MethodPut, itemPath, makeUpdateBody(created.UpdatedAt))
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s stale PUT expected 409, got %d %s", name, rec.Code, rec.Body.String())
		}

		// Update with missing updated_at fails with 409 Conflict
		rec = doReq(http.MethodPut, itemPath, missingUpdatedAtBody)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s missing updated_at PUT expected 409, got %d %s", name, rec.Code, rec.Body.String())
		}

		// Update with latest updated_at succeeds
		time.Sleep(2 * time.Millisecond)
		rec = doReq(http.MethodPut, itemPath, makeUpdateBody(updated.UpdatedAt))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s fresh PUT failed: %d %s", name, rec.Code, rec.Body.String())
		}
		return created.ID
	}

	profID := assertCAS(
		"profile",
		"/api/v1/profiles",
		`{"name":"cas-p"}`,
		func(u string) string { return fmt.Sprintf(`{"name":"cas-p","description":"edited","updated_at":%q}`, u) },
		`{"name":"cas-p","description":"no-ts"}`,
	)

	assertCAS(
		"cookie_source",
		"/api/v1/cookies",
		`{"name":"cas-c","type":"cookie_store"}`,
		func(u string) string { return fmt.Sprintf(`{"name":"cas-c","type":"cookie_store","description":"edited","updated_at":%q}`, u) },
		`{"name":"cas-c","type":"cookie_store"}`,
	)

	assertCAS(
		"env",
		"/api/v1/envs",
		`{"name":"cas-e","vars":{"A":"1"}}`,
		func(u string) string { return fmt.Sprintf(`{"name":"cas-e","vars":{"A":"2"},"updated_at":%q}`, u) },
		`{"name":"cas-e","vars":{"A":"3"}}`,
	)

	assertCAS(
		"assertion",
		"/api/v1/assertions",
		`{"name":"cas-a","status_codes":"200"}`,
		func(u string) string { return fmt.Sprintf(`{"name":"cas-a","status_codes":"200-299","updated_at":%q}`, u) },
		`{"name":"cas-a","status_codes":"200"}`,
	)

	assertCAS(
		"template",
		"/api/v1/templates",
		`{"name":"cas-tpl","type":"js","script":"return 0;"}`,
		func(u string) string { return fmt.Sprintf(`{"name":"cas-tpl","type":"js","script":"return 0;","note":"edited","updated_at":%q}`, u) },
		`{"name":"cas-tpl","type":"js","script":"return 0;"}`,
	)

	assertCAS(
		"task",
		"/api/v1/tasks",
		fmt.Sprintf(`{"name":"cas-t","profile_id":%d,"url":"https://example.com"}`, profID),
		func(u string) string { return fmt.Sprintf(`{"enabled":false,"updated_at":%q}`, u) },
		`{"enabled":true}`,
	)
}

func TestDisableOrDeleteTaskCancelsRunningInstances(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	profID := profiles[0].ID

	started := make(chan struct{}, 4)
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

	authMgr, _, err := auth.NewManager(st)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := authMgr.SetAdminToken("test-token"); err != nil {
		t.Fatalf("SetAdminToken: %v", err)
	}
	r := runner.NewRunner(st, nil)
	sched := scheduler.New(st, r, nil)
	if err := sched.Start(context.Background()); err != nil {
		t.Fatalf("scheduler Start: %v", err)
	}
	defer sched.Stop()

	srv := NewServer(st, authMgr, r, sched, nil, nil, "test")
	handler := srv.Handler()

	createTask := func(name string) store.Task {
		task := store.Task{
			Name:           name,
			TaskType:       "url",
			ProfileID:      profID,
			URL:            targetSrv.URL,
			CronExpr:       "0 8 * * *",
			TimeoutSeconds: 30,
			Enabled:        true,
		}
		if err := st.CreateTask(&task); err != nil {
			t.Fatalf("CreateTask %s: %v", name, err)
		}
		return task
	}

	startManualRun := func(taskID int64) <-chan int {
		done := make(chan int, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/run", taskID), nil)
			req.Header.Set("Authorization", "Bearer test-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			done <- rec.Code
		}()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("task #%d did not reach target server", taskID)
		}
		return done
	}

	// 1. Disable via PUT /api/v1/tasks/{id}
	t1 := createTask("disable-single")
	done1 := startManualRun(t1.ID)

	disableBody := fmt.Sprintf(`{"enabled":false,"updated_at":%q}`, t1.UpdatedAt.Format(time.RFC3339Nano))
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/tasks/%d", t1.ID), bytes.NewBufferString(disableBody))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable task status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case code := <-done1:
		if code != http.StatusOK {
			t.Fatalf("expected 200 log response after cancel, got %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("running task was not stopped on single disable")
	}

	// 2. Disable via POST /api/v1/tasks/batch
	t2 := createTask("disable-batch")
	done2 := startManualRun(t2.ID)

	batchBody := fmt.Sprintf(`{"task_ids":[%d],"action":"disable"}`, t2.ID)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch", bytes.NewBufferString(batchBody))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch disable status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatalf("running task was not stopped on batch disable")
	}

	// 3. Delete via DELETE /api/v1/tasks/{id}
	t3 := createTask("delete-running")
	done3 := startManualRun(t3.ID)

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/tasks/%d", t3.ID), nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete task status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-done3:
	case <-time.After(3 * time.Second):
		t.Fatalf("running task was not stopped on delete")
	}
}

func TestHandleTestProfileProxy(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr, _, err := auth.NewManager(st)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := authMgr.SetAdminToken("test-token"); err != nil {
		t.Fatalf("SetAdminToken: %v", err)
	}
	srv := NewServer(st, authMgr, nil, nil, nil, nil, "test")
	handler := srv.Handler()

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Not found
	rec := doReq(http.MethodPost, "/api/v1/profiles/99999/test-proxy", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing profile, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Profile without proxy -> 400
	noProxy := store.Profile{Name: "no-proxy", TLSProfile: "latest", AcceptLanguage: "en-US"}
	if err := st.CreateProfile(&noProxy); err != nil {
		t.Fatalf("create no-proxy profile: %v", err)
	}
	rec = doReq(http.MethodPost, fmt.Sprintf("/api/v1/profiles/%d/test-proxy", noProxy.ID), "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when profile has no proxy, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Profile with mock HTTP proxy -> 200
	mockProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "ip=203.0.113.10\nloc=JP\n")
	}))
	defer mockProxy.Close()

	withProxy := store.Profile{
		Name:           "with-proxy",
		TLSProfile:     "latest",
		AcceptLanguage: "en-US",
		ProxyURL:       mockProxy.URL,
	}
	if err := st.CreateProfile(&withProxy); err != nil {
		t.Fatalf("create with-proxy profile: %v", err)
	}
	rec = doReq(http.MethodPost, fmt.Sprintf("/api/v1/profiles/%d/test-proxy", withProxy.ID), `{"target_url":"http://example.com/cdn-cgi/trace"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for working proxy, got %d body=%s", rec.Code, rec.Body.String())
	}
	var res runner.ProxyTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !res.OK || res.IP != "203.0.113.10" || res.Location != "JP" || res.StatusCode != http.StatusOK {
		t.Fatalf("unexpected proxy test result: %+v", res)
	}
}

func TestSettingsDetectedBunPathInMemory(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	dataDir := t.TempDir()
	binDir := filepath.Join(dataDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	mockBun := filepath.Join(binDir, "bun")
	if err := os.WriteFile(mockBun, []byte("#!/bin/sh\necho '1.2.3'\n"), 0o755); err != nil {
		t.Fatalf("write mock bun: %v", err)
	}

	r := runner.NewRunner(st, notify.NewTelegramNotifier())
	r.SetDataDir(dataDir)
	r.SetDetectedBunPath("/startup/bun")

	srv := &Server{store: st, runner: r}

	// GET /api/v1/settings returns in-memory detected_bun_path while bun_path stays empty
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	rec := httptest.NewRecorder()
	srv.handleGetSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handleGetSettings: %d %s", rec.Code, rec.Body.String())
	}
	var cfg store.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if cfg.BunPath != "" {
		t.Fatalf("expected persisted bun_path to remain empty, got %q", cfg.BunPath)
	}
	if cfg.DetectedBunPath != "/startup/bun" {
		t.Fatalf("expected detected_bun_path=/startup/bun, got %q", cfg.DetectedBunPath)
	}
	if cfg.SchedulerTimezone == "" {
		t.Fatalf("expected non-empty scheduler_timezone")
	}

	// GET /api/v1/settings/bun/detect updates in-memory detected_bun_path without persisting bun_path
	req = httptest.NewRequest(http.MethodGet, "/api/v1/settings/bun/detect", nil)
	rec = httptest.NewRecorder()
	srv.handleDetectBun(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handleDetectBun: %d %s", rec.Code, rec.Body.String())
	}
	var detectRes struct {
		Runtimes        []runner.BunRuntimeInfo `json:"runtimes"`
		DetectedBunPath string                  `json:"detected_bun_path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detectRes); err != nil {
		t.Fatalf("unmarshal detect response: %v", err)
	}
	if detectRes.DetectedBunPath != mockBun {
		t.Fatalf("expected detected_bun_path=%q, got %q", mockBun, detectRes.DetectedBunPath)
	}
	if r.DetectedBunPath() != mockBun {
		t.Fatalf("expected runner.DetectedBunPath()=%q, got %q", mockBun, r.DetectedBunPath())
	}
	dbCfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if dbCfg.BunPath != "" {
		t.Fatalf("expected DB bun_path to remain empty after detect, got %q", dbCfg.BunPath)
	}
}

func TestLogScreenshotEndpointAndCleanup(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	dataDir := t.TempDir()
	r := runner.NewRunner(st, notify.NewTelegramNotifier())
	r.SetDataDir(dataDir)
	srv := &Server{store: st, runner: r}

	p := &store.Profile{Name: "p1", TLSProfile: "chrome_120"}
	if err := st.CreateProfile(p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	task := &store.Task{Name: "t1", ProfileID: p.ID, TaskType: "url", URL: "https://example.com", Method: "GET", Enabled: true}
	if err := st.CreateTask(task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	shotsDir := filepath.Join(dataDir, "screenshots")
	if err := os.MkdirAll(shotsDir, 0o755); err != nil {
		t.Fatalf("mkdir screenshots: %v", err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}
	shotName := "task_1_test.png"
	shotPath := filepath.Join(shotsDir, shotName)
	if err := os.WriteFile(shotPath, pngBytes, 0o644); err != nil {
		t.Fatalf("write screenshot: %v", err)
	}

	logEntry := store.TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: p.Name,
		Status:      "success",
		HTTPStatus:  200,
		Screenshot:  shotName,
		TriggeredBy: "manual",
	}
	if err := st.InsertTaskLog(&logEntry); err != nil {
		t.Fatalf("InsertTaskLog: %v", err)
	}

	// 1. GET /api/v1/logs/{id}/screenshot returns 200 image/png
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/"+strconv.FormatInt(logEntry.ID, 10)+"/screenshot", nil)
	req.SetPathValue("id", strconv.FormatInt(logEntry.ID, 10))
	rec := httptest.NewRecorder()
	srv.handleGetLogScreenshot(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("expected image/png, got %q", ct)
	}
	if string(rec.Body.Bytes()) != string(pngBytes) {
		t.Fatalf("unexpected screenshot body")
	}

	// 2. DELETE /api/v1/logs?task_id=... removes both log and screenshot file
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/logs?task_id="+strconv.FormatInt(task.ID, 10), nil)
	delRec := httptest.NewRecorder()
	srv.handleClearLogs(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleClearLogs, got %d: %s", delRec.Code, delRec.Body.String())
	}
	if _, err := os.Stat(shotPath); !os.IsNotExist(err) {
		t.Fatalf("expected screenshot file to be deleted after ClearTaskLogs, stat err=%v", err)
	}
}

func TestDatabaseMaintenanceHandlers(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srv := NewServer(st, nil, nil, nil, nil, nil, "dev")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/database", nil)
	rec := httptest.NewRecorder()
	srv.handleGetDatabaseStats(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleGetDatabaseStats, got %d: %s", rec.Code, rec.Body.String())
	}
	var stats store.DatabaseStats
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil {
		t.Fatalf("unmarshal stats: %v", err)
	}
	if stats.PageSize <= 0 || stats.PageCount <= 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	vacReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/database/vacuum", nil)
	vacRec := httptest.NewRecorder()
	srv.handleVacuumDatabase(vacRec, vacReq)
	if vacRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleVacuumDatabase, got %d: %s", vacRec.Code, vacRec.Body.String())
	}
	var vacResp struct {
		Stats          store.DatabaseStats `json:"stats"`
		ReclaimedBytes int64               `json:"reclaimed_bytes"`
	}
	if err := json.Unmarshal(vacRec.Body.Bytes(), &vacResp); err != nil {
		t.Fatalf("unmarshal vacuum response: %v", err)
	}
	if vacResp.Stats.FreelistCount != 0 {
		t.Fatalf("expected freelist_count 0 after vacuum, got %d", vacResp.Stats.FreelistCount)
	}
}

func TestPartialSaveSettings(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.SaveSettings(store.Settings{
		TelegramBotToken:          "bot-token-1",
		TelegramChatID:            "chat-1",
		TelegramNotifyMode:        "always",
		BrowserCDPURL:             "http://127.0.0.1:9222",
		LogRetentionDays:          31,
		MaxConcurrentTasks:        12,
		MaxConcurrentBrowserTasks: 4,
		MaxConcurrentBunTasks:     5,
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	srv := NewServer(st, nil, nil, nil, nil, nil, "dev")

	// Update only log_retention_days; other fields must remain intact.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewBufferString(`{"log_retention_days": 7}`))
	rec := httptest.NewRecorder()
	srv.handleSaveSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var saved store.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if saved.LogRetentionDays != 7 {
		t.Fatalf("expected log_retention_days 7, got %d", saved.LogRetentionDays)
	}
	if saved.MaxConcurrentTasks != 12 || saved.MaxConcurrentBrowserTasks != 4 || saved.MaxConcurrentBunTasks != 5 || saved.TelegramBotToken != "bot-token-1" || saved.BrowserCDPURL != "http://127.0.0.1:9222" {
		t.Fatalf("partial update overwrote unrelated settings: %+v", saved)
	}
}

package store

import (
	"testing"
	"time"
)

func TestStoreCRUD(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Default profile should be seeded with tls_profile = 'latest'
	profiles, err := st.ListProfiles()
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	if len(profiles) != 1 || profiles[0].TLSProfile != "latest" || profiles[0].Name != "Default" {
		t.Fatalf("unexpected seeded profiles: %+v", profiles)
	}

	// Create cookie source
	cs := CookieSource{
		Name:      "Personal CloudCookie",
		Type:      "cloudcookie",
		ServerURL: "https://cloudcookie.sagan.me/",
		E2EKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Slot:      1,
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	if cs.ServerURL != "https://cloudcookie.sagan.me" {
		t.Fatalf("expected trimmed server url, got %q", cs.ServerURL)
	}

	// Create second profile with note and cookie source
	p2 := Profile{
		Name:                  "Alt Account",
		Note:                  "Secondary browser identity",
		DefaultCookieSourceID: &cs.ID,
	}
	if err := st.CreateProfile(&p2); err != nil {
		t.Fatalf("CreateProfile p2: %v", err)
	}
	if p2.TLSProfile != "latest" {
		t.Fatalf("unexpected p2 defaults: %+v", p2)
	}

	// Creating task without profile_id must fail
	badTask := Task{URL: "https://example.com/api/checkin"}
	if err := st.CreateTask(&badTask); err == nil {
		t.Fatal("expected CreateTask without profile_id to fail")
	}

	// Create url task with URL and explicit profile_id
	task := Task{
		URL:       "https://example.com/api/checkin",
		Note:      "Daily check-in note",
		Tags:      []string{" daily ", "forum", "daily", ""},
		ProfileID: p2.ID,
		Enabled:   true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if task.Name != "example.com" {
		t.Fatalf("expected derived name 'example.com', got %q", task.Name)
	}
	if task.Note != "Daily check-in note" {
		t.Fatalf("expected note 'Daily check-in note', got %q", task.Note)
	}
	if task.Method != "GET" || task.CronExpr != "~ 8 * * *" {
		t.Fatalf("unexpected defaults: method=%q cron=%q", task.Method, task.CronExpr)
	}
	if len(task.Tags) != 2 || task.Tags[0] != "daily" || task.Tags[1] != "forum" {
		t.Fatalf("expected normalized tags [daily forum], got %v", task.Tags)
	}

	// Update task with explicit name and updated tags
	task.Name = "My Check-in"
	task.Note = "Updated task note"
	task.Tags = []string{"forum", "vip"}
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if task.Name != "My Check-in" || task.Note != "Updated task note" || len(task.Tags) != 2 || task.Tags[0] != "forum" || task.Tags[1] != "vip" {
		t.Fatalf("unexpected updated task: name=%q note=%q tags=%v", task.Name, task.Note, task.Tags)
	}

	// Log & update result
	now := time.Now().UTC()
	if err := st.InsertTaskLog(&TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: profiles[0].Name,
		Status:      "success",
		HTTPStatus:  200,
		DurationMs:  123,
		CookiesUsed: 3,
		Message:     "HTTP 200 OK",
		TriggeredBy: "manual",
	}); err != nil {
		t.Fatalf("InsertTaskLog: %v", err)
	}
	if err := st.UpdateTaskRunResult(task.ID, "success", 200, "HTTP 200 OK", now); err != nil {
		t.Fatalf("UpdateTaskRunResult: %v", err)
	}

	logs, err := st.ListTaskLogs(task.ID, 10)
	if err != nil || len(logs) != 1 {
		t.Fatalf("ListTaskLogs: len=%d err=%v", len(logs), err)
	}

	// Settings
	cfg := Settings{
		TelegramBotToken:   "123:abc",
		TelegramChatID:     "999",
		TelegramNotifyMode: "always",
	}
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	gotCfg, err := st.GetSettings()
	if err != nil || gotCfg.TelegramBotToken != "123:abc" || gotCfg.TelegramNotifyMode != "always" {
		t.Fatalf("GetSettings: %+v err=%v", gotCfg, err)
	}

	// Envs CRUD & Profile env_id
	env := Env{
		Name:        "Forum Secrets",
		Description: "Tokens for daily check-in",
		Vars: map[string]string{
			" API_TOKEN ": "secret-123",
			"":            "ignored",
		},
	}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}
	if env.Vars["API_TOKEN"] != "secret-123" || len(env.Vars) != 1 {
		t.Fatalf("unexpected normalized env vars: %+v", env.Vars)
	}

	p2.EnvID = &env.ID
	if err := st.UpdateProfile(&p2); err != nil {
		t.Fatalf("UpdateProfile with EnvID: %v", err)
	}
	gotP2, err := st.GetProfile(p2.ID)
	if err != nil || gotP2.EnvID == nil || *gotP2.EnvID != env.ID {
		t.Fatalf("expected Profile EnvID=%d, got %+v err=%v", env.ID, gotP2.EnvID, err)
	}

	env.Vars["EXTRA"] = "val2"
	if err := st.UpdateEnv(&env); err != nil {
		t.Fatalf("UpdateEnv: %v", err)
	}
	envs, err := st.ListEnvs()
	if err != nil || len(envs) != 1 || envs[0].Vars["EXTRA"] != "val2" {
		t.Fatalf("ListEnvs: %+v err=%v", envs, err)
	}

	if err := st.DeleteEnv(env.ID); err != nil {
		t.Fatalf("DeleteEnv: %v", err)
	}
	gotP2After, err := st.GetProfile(p2.ID)
	if err != nil || gotP2After.EnvID != nil {
		t.Fatalf("expected Profile EnvID=nil after DeleteEnv, got %+v err=%v", gotP2After.EnvID, err)
	}

	// Debug mode & debug_log persistence
	task.DebugMode = true
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("UpdateTask DebugMode: %v", err)
	}
	gotTask, err := st.GetTask(task.ID)
	if err != nil || !gotTask.DebugMode {
		t.Fatalf("expected DebugMode=true, got %+v err=%v", gotTask.DebugMode, err)
	}

	dbgLog := TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: profiles[0].Name,
		Status:      "failed",
		HTTPStatus:  403,
		DurationMs:  50,
		Message:     "forbidden",
		DebugLog:    "=== Request ===\nGET https://example.com\n",
		TriggeredBy: "manual",
	}
	if err := st.InsertTaskLog(&dbgLog); err != nil {
		t.Fatalf("InsertTaskLog debug: %v", err)
	}
	listed, err := st.ListTaskLogs(task.ID, 10)
	if err != nil || len(listed) == 0 || !listed[0].HasDebugLog || listed[0].DebugLog != "" {
		t.Fatalf("expected HasDebugLog=true and omitted DebugLog in list, got %+v err=%v", listed, err)
	}
	fullLog, err := st.GetTaskLog(dbgLog.ID)
	if err != nil || fullLog.DebugLog != dbgLog.DebugLog || !fullLog.HasDebugLog {
		t.Fatalf("GetTaskLog: got %+v err=%v", fullLog, err)
	}

	if err := st.ClearTaskLogs(0); err != nil {
		t.Fatalf("ClearTaskLogs: %v", err)
	}
	afterClear, err := st.ListTaskLogs(0, 10)
	if err != nil || len(afterClear) != 0 {
		t.Fatalf("expected 0 logs after ClearTaskLogs, got %d err=%v", len(afterClear), err)
	}

	// Per-task cookie cache CRUD
	if err := st.SetTaskCookieCache(task.ID, cs.ID, `{"cookies":{}}`); err != nil {
		t.Fatalf("SetTaskCookieCache: %v", err)
	}
	gotCSID, gotJSON, err := st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != cs.ID || gotJSON != `{"cookies":{}}` {
		t.Fatalf("GetTaskCookieCache: csID=%d json=%q err=%v", gotCSID, gotJSON, err)
	}
	if err := st.ClearTaskCookieCache(task.ID); err != nil {
		t.Fatalf("ClearTaskCookieCache: %v", err)
	}
	gotCSID, gotJSON, err = st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != 0 || gotJSON != "" {
		t.Fatalf("expected empty cookie cache after clear, got csID=%d json=%q err=%v", gotCSID, gotJSON, err)
	}
}

func TestSavedFiltersCRUD(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	sf := &SavedFilter{
		Name:        "Failed tasks",
		QueryString: "?status=failed&sort=name&order=desc",
	}
	if err := st.CreateSavedFilter(sf); err != nil {
		t.Fatalf("CreateSavedFilter: %v", err)
	}
	if sf.ID == 0 || sf.QueryString != "status=failed&sort=name&order=desc" {
		t.Fatalf("unexpected saved filter: %+v", sf)
	}

	items, err := st.ListSavedFilters()
	if err != nil || len(items) != 1 || items[0].Name != "Failed tasks" {
		t.Fatalf("ListSavedFilters: got %+v err=%v", items, err)
	}

	if err := st.DeleteSavedFilter(sf.ID); err != nil {
		t.Fatalf("DeleteSavedFilter: %v", err)
	}
	if err := st.DeleteSavedFilter(sf.ID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound on second delete, got %v", err)
	}
}

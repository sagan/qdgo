package store

import (
	"errors"
	"path/filepath"
	"strings"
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
		Name:        "Personal CloudCookie",
		Description: "My Chrome sync",
		Type:        "cloudcookie",
		ServerURL:   "https://cloudcookie.sagan.me/",
		E2EKey:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Slot:        1,
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	if cs.ServerURL != "https://cloudcookie.sagan.me" || cs.Description != "My Chrome sync" {
		t.Fatalf("unexpected cookie source: %+v", cs)
	}

	// Create second profile with description and cookie source
	p2 := Profile{
		Name:                  "Alt Account",
		Description:           "Secondary browser identity",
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
	t1, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask after success: %v", err)
	}
	if t1.LastSuccessAt == nil || !t1.LastSuccessAt.Equal(now) {
		t.Fatalf("expected LastSuccessAt=%v, got %v", now, t1.LastSuccessAt)
	}
	failTime := now.Add(time.Minute)
	if err := st.UpdateTaskRunResult(task.ID, "failed", 500, "HTTP 500", failTime); err != nil {
		t.Fatalf("UpdateTaskRunResult failed: %v", err)
	}
	t1, err = st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask after failure: %v", err)
	}
	if t1.LastStatus != "failed" {
		t.Fatalf("expected LastStatus=failed, got %q", t1.LastStatus)
	}
	if t1.LastSuccessAt == nil || !t1.LastSuccessAt.Equal(now) {
		t.Fatalf("expected LastSuccessAt preserved=%v, got %v", now, t1.LastSuccessAt)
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

	if err := st.DeleteEnv(env.ID); !errors.Is(err, ErrEnvInUse) {
		t.Fatalf("expected ErrEnvInUse while profile references env, got %v", err)
	}
	p2.EnvID = nil
	if err := st.UpdateProfile(&p2); err != nil {
		t.Fatalf("UpdateProfile clearing EnvID: %v", err)
	}
	if err := st.DeleteEnv(env.ID); err != nil {
		t.Fatalf("DeleteEnv after unlinking profile: %v", err)
	}
	gotP2After, err := st.GetProfile(p2.ID)
	if err != nil || gotP2After.EnvID != nil {
		t.Fatalf("expected Profile EnvID=nil, got %+v err=%v", gotP2After.EnvID, err)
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
	gotCSID, gotJSON, gotStale, err := st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != cs.ID || gotJSON != `{"cookies":{}}` || gotStale {
		t.Fatalf("GetTaskCookieCache: csID=%d json=%q stale=%v err=%v", gotCSID, gotJSON, gotStale, err)
	}
	if err := st.MarkTaskCookieCacheStale(task.ID); err != nil {
		t.Fatalf("MarkTaskCookieCacheStale: %v", err)
	}
	gotCSID, gotJSON, gotStale, err = st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != cs.ID || gotJSON != `{"cookies":{}}` || !gotStale {
		t.Fatalf("expected stale=true with preserved cache, got csID=%d json=%q stale=%v err=%v", gotCSID, gotJSON, gotStale, err)
	}
	if err := st.SetTaskCookieCache(task.ID, cs.ID, `{"cookies":{"a":[]}}`); err != nil {
		t.Fatalf("SetTaskCookieCache refresh: %v", err)
	}
	gotCSID, gotJSON, gotStale, err = st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != cs.ID || gotJSON != `{"cookies":{"a":[]}}` || gotStale {
		t.Fatalf("expected stale=false after refresh, got csID=%d json=%q stale=%v err=%v", gotCSID, gotJSON, gotStale, err)
	}
	if err := st.ClearTaskCookieCache(task.ID); err != nil {
		t.Fatalf("ClearTaskCookieCache: %v", err)
	}
	gotCSID, gotJSON, gotStale, err = st.GetTaskCookieCache(task.ID)
	if err != nil || gotCSID != 0 || gotJSON != "" || gotStale {
		t.Fatalf("expected empty cookie cache after clear, got csID=%d json=%q stale=%v err=%v", gotCSID, gotJSON, gotStale, err)
	}

	// CloudCookie slot -1 & slot rotation state
	allSlotCS := CookieSource{
		Name:      "All Slots",
		Type:      "cloudcookie",
		ServerURL: "https://cloudcookie.example.com",
		E2EKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Slot:      -1,
	}
	if err := st.CreateCookieSource(&allSlotCS); err != nil {
		t.Fatalf("CreateCookieSource slot -1: %v", err)
	}
	if allSlotCS.Slot != -1 {
		t.Fatalf("expected slot -1, got %d", allSlotCS.Slot)
	}
	badSlotCS := CookieSource{
		Name: "Bad Slot",
		Type: "cloudcookie",
		Slot: -2,
	}
	if err := st.CreateCookieSource(&badSlotCS); err == nil {
		t.Fatalf("expected error for slot -2")
	}
	if err := st.SetTaskCloudCookieSlotState(task.ID, allSlotCS.ID, 3, true); err != nil {
		t.Fatalf("SetTaskCloudCookieSlotState: %v", err)
	}
	gotSlotCSID, gotSlot, gotRotate, err := st.GetTaskCloudCookieSlotState(task.ID)
	if err != nil || gotSlotCSID != allSlotCS.ID || gotSlot != 3 || !gotRotate {
		t.Fatalf("GetTaskCloudCookieSlotState: csID=%d slot=%d rotate=%v err=%v", gotSlotCSID, gotSlot, gotRotate, err)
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

func TestDeleteProfileInUse(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	p2 := Profile{Name: "Second Profile"}
	if err := st.CreateProfile(&p2); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	task := Task{
		Name:      "task-using-p2",
		TaskType:  "url",
		ProfileID: p2.ID,
		URL:       "https://example.com",
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	gotP2, err := st.GetProfile(p2.ID)
	if err != nil || gotP2.TaskCount != 1 {
		t.Fatalf("expected TaskCount=1, got %+v err=%v", gotP2.TaskCount, err)
	}

	if err := st.DeleteProfile(p2.ID); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("expected ErrProfileInUse, got %v", err)
	}

	// Profile and task must still exist
	if _, err := st.GetProfile(p2.ID); err != nil {
		t.Fatalf("expected profile to still exist, got %v", err)
	}
	if _, err := st.GetTask(task.ID); err != nil {
		t.Fatalf("expected task to still exist, got %v", err)
	}

	// Delete the task, then deleting the profile should succeed
	if err := st.DeleteTask(task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if err := st.DeleteProfile(p2.ID); err != nil {
		t.Fatalf("expected DeleteProfile to succeed after task removal, got %v", err)
	}
}

func TestDeleteCookieSourceAndEnvInUse(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	cs := CookieSource{Name: "CS In Use", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	env := Env{Name: "Env In Use", Vars: map[string]string{"K": "V"}}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}

	p := Profile{
		Name:                  "Linked Profile",
		DefaultCookieSourceID: &cs.ID,
		EnvID:                 &env.ID,
	}
	if err := st.CreateProfile(&p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	gotCS, err := st.GetCookieSource(cs.ID)
	if err != nil || gotCS.ProfileCount != 1 {
		t.Fatalf("expected CookieSource ProfileCount=1, got %d err=%v", gotCS.ProfileCount, err)
	}
	gotEnv, err := st.GetEnv(env.ID)
	if err != nil || gotEnv.ProfileCount != 1 {
		t.Fatalf("expected Env ProfileCount=1, got %d err=%v", gotEnv.ProfileCount, err)
	}

	if err := st.DeleteCookieSource(cs.ID); !errors.Is(err, ErrCookieSourceInUse) {
		t.Fatalf("expected ErrCookieSourceInUse, got %v", err)
	}
	if err := st.DeleteEnv(env.ID); !errors.Is(err, ErrEnvInUse) {
		t.Fatalf("expected ErrEnvInUse, got %v", err)
	}

	// Unlink profile and verify deletion succeeds
	p.DefaultCookieSourceID = nil
	p.EnvID = nil
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if err := st.DeleteCookieSource(cs.ID); err != nil {
		t.Fatalf("DeleteCookieSource after unlink: %v", err)
	}
	if err := st.DeleteEnv(env.ID); err != nil {
		t.Fatalf("DeleteEnv after unlink: %v", err)
	}
}

func TestDeleteAssertionInUse(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %+v err=%v", profiles, err)
	}

	a := Assertion{Name: "OK 200", StatusCodes: "200"}
	if err := st.CreateAssertion(&a); err != nil {
		t.Fatalf("CreateAssertion: %v", err)
	}

	task := Task{
		Name:        "task-using-assertion",
		TaskType:    "url",
		ProfileID:   profiles[0].ID,
		AssertionID: &a.ID,
		URL:         "https://example.com",
		CronExpr:    "0 8 * * *",
		Enabled:     true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	gotA, err := st.GetAssertion(a.ID)
	if err != nil || gotA.TaskCount != 1 {
		t.Fatalf("expected Assertion TaskCount=1, got %d err=%v", gotA.TaskCount, err)
	}

	if err := st.DeleteAssertion(a.ID); !errors.Is(err, ErrAssertionInUse) {
		t.Fatalf("expected ErrAssertionInUse, got %v", err)
	}

	// Unlink task and verify deletion succeeds
	task.AssertionID = nil
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if err := st.DeleteAssertion(a.ID); err != nil {
		t.Fatalf("DeleteAssertion after unlink: %v", err)
	}
}

func TestParseDotEnvAndTemplates(t *testing.T) {
	vars, err := ParseDotEnv(`
# comment
FOO=bar
export BAR="hello\nworld"
SINGLE='literal # not comment'
URL=https://example.com#frag
INLINE=val # inline comment
`)
	if err != nil {
		t.Fatalf("ParseDotEnv: %v", err)
	}
	if vars["FOO"] != "bar" || vars["BAR"] != "hello\nworld" || vars["SINGLE"] != "literal # not comment" || vars["URL"] != "https://example.com#frag" || vars["INLINE"] != "val" {
		t.Fatalf("unexpected parsed env vars: %+v", vars)
	}
	if _, err := ParseDotEnv("INVALID_LINE"); err == nil {
		t.Fatal("expected error for invalid .env line without '='")
	}

	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}

	tpl := Template{
		Name:   "JS Checkin",
		Type:   "js",
		Script: "console.log(env.URL);",
		Note:   "Reusable checkin",
	}
	if err := st.CreateTemplate(&tpl); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}

	task := Task{
		Name:       "templated-js-task",
		TaskType:   "js",
		TemplateID: &tpl.ID,
		ProfileID:  profiles[0].ID,
		URL:        "https://${HOST}/checkin",
		Env:        "HOST=example.com",
		CronExpr:   "0 8 * * *",
		Enabled:    true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask with template: %v", err)
	}
	if task.URL != "https://${HOST}/checkin" {
		t.Fatalf("expected task.URL preserved for js task, got %q", task.URL)
	}

	gotTpl, err := st.GetTemplate(tpl.ID)
	if err != nil || gotTpl.TaskCount != 1 {
		t.Fatalf("expected Template TaskCount=1, got %d err=%v", gotTpl.TaskCount, err)
	}
	if err := st.DeleteTemplate(tpl.ID); !errors.Is(err, ErrTemplateInUse) {
		t.Fatalf("expected ErrTemplateInUse, got %v", err)
	}

	// Unlink template (switch to custom script) and delete template
	task.TemplateID = nil
	task.Script = "return 0;"
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if err := st.DeleteTemplate(tpl.ID); err != nil {
		t.Fatalf("DeleteTemplate after unlink: %v", err)
	}
}

func TestCreateJSTaskWithTemplateExtractsURL(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}

	tplWithURL := Template{
		Name:   "Checkin With URL",
		Type:   "js",
		Script: "await fetch('https://checkin.example.com/api/sign');\nawait fetch('http://second.example.com/other');",
	}
	if err := st.CreateTemplate(&tplWithURL); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}

	// Empty URL and empty Name -> extracts first http(s) URL and derives task name
	t1 := Task{
		TaskType:   "js",
		TemplateID: &tplWithURL.ID,
		ProfileID:  profiles[0].ID,
		CronExpr:   "0 8 * * *",
	}
	if err := st.CreateTask(&t1); err != nil {
		t.Fatalf("CreateTask t1: %v", err)
	}
	if t1.URL != "https://checkin.example.com/api/sign" {
		t.Fatalf("expected extracted URL, got %q", t1.URL)
	}
	if t1.Name != "checkin.example.com" {
		t.Fatalf("expected derived Name %q, got %q", "checkin.example.com", t1.Name)
	}

	// Explicit URL provided -> preserves explicit URL
	t2 := Task{
		Name:       "custom-url-task",
		TaskType:   "js",
		TemplateID: &tplWithURL.ID,
		ProfileID:  profiles[0].ID,
		URL:        "https://override.example.com/sign",
		CronExpr:   "0 8 * * *",
	}
	if err := st.CreateTask(&t2); err != nil {
		t.Fatalf("CreateTask t2: %v", err)
	}
	if t2.URL != "https://override.example.com/sign" {
		t.Fatalf("expected explicit URL preserved, got %q", t2.URL)
	}

	// Template without any http(s) URL -> URL stays empty, Name defaults to "JS Task"
	tplNoURL := Template{
		Name:   "No URL",
		Type:   "js",
		Script: "console.log(process.env.URL || 'none');",
	}
	if err := st.CreateTemplate(&tplNoURL); err != nil {
		t.Fatalf("CreateTemplate no URL: %v", err)
	}
	t3 := Task{
		TaskType:   "js",
		TemplateID: &tplNoURL.ID,
		ProfileID:  profiles[0].ID,
		CronExpr:   "0 8 * * *",
	}
	if err := st.CreateTask(&t3); err != nil {
		t.Fatalf("CreateTask t3: %v", err)
	}
	if t3.URL != "" {
		t.Fatalf("expected empty URL, got %q", t3.URL)
	}
	if t3.Name != "JS Task" {
		t.Fatalf("expected default Name %q, got %q", "JS Task", t3.Name)
	}
}

func TestURLTemplateAndTask(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}

	// url template cannot enable full_runtime
	badTpl := Template{
		Name:        "Bad URL Tpl",
		Type:        "url",
		Script:      "(() => ({ ok: true }))()",
		FullRuntime: true,
	}
	if err := st.CreateTemplate(&badTpl); err == nil {
		t.Fatalf("expected error creating url template with full_runtime=true")
	}

	urlTpl := Template{
		Name:   "URL Checkin Tpl",
		Type:   "url",
		Script: "(() => ({ ok: true }))()",
		Note:   "clicks checkin button",
	}
	if err := st.CreateTemplate(&urlTpl); err != nil {
		t.Fatalf("CreateTemplate url: %v", err)
	}

	// Creating a url task from url template without URL must fail
	missingURLTask := Task{
		TaskType:   "url",
		TemplateID: &urlTpl.ID,
		ProfileID:  profiles[0].ID,
		CronExpr:   "0 8 * * *",
	}
	if err := st.CreateTask(&missingURLTask); err == nil {
		t.Fatalf("expected error creating url task from url template without URL")
	}

	// Creating a url task from url template auto-enables real_browser even if false
	okTask := Task{
		TaskType:    "url",
		TemplateID:  &urlTpl.ID,
		ProfileID:   profiles[0].ID,
		URL:         "https://example.com/checkin",
		RealBrowser: false,
		CronExpr:    "0 8 * * *",
	}
	if err := st.CreateTask(&okTask); err != nil {
		t.Fatalf("CreateTask url from template: %v", err)
	}
	if !okTask.RealBrowser {
		t.Fatalf("expected RealBrowser=true when created from url template")
	}

	// Updating keeps RealBrowser=true
	okTask.RealBrowser = false
	if err := st.UpdateTask(&okTask); err != nil {
		t.Fatalf("UpdateTask url from template: %v", err)
	}
	if !okTask.RealBrowser {
		t.Fatalf("expected RealBrowser=true when updated with url template")
	}
}

func TestLogRetentionAndPagination(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Default log retention days should be 31
	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if cfg.LogRetentionDays != DefaultLogRetentionDays {
		t.Fatalf("expected default LogRetentionDays=%d, got %d", DefaultLogRetentionDays, cfg.LogRetentionDays)
	}

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := Task{
		Name:      "retention-test",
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

	// Insert 5 logs and backdate the first 2 by 40 days
	for i := 0; i < 5; i++ {
		l := TaskLog{
			TaskID:      task.ID,
			TaskName:    task.Name,
			ProfileName: profiles[0].Name,
			Status:      "success",
			HTTPStatus:  200,
			Message:     "ok",
			TriggeredBy: "manual",
		}
		if err := st.InsertTaskLog(&l); err != nil {
			t.Fatalf("InsertTaskLog %d: %v", i, err)
		}
		if i < 2 {
			oldTime := time.Now().UTC().AddDate(0, 0, -40)
			if _, err := st.db.Exec(`UPDATE task_logs SET created_at = ? WHERE id = ?`, oldTime, l.ID); err != nil {
				t.Fatalf("backdate log: %v", err)
			}
		}
	}

	// Pagination check: limit 2, offset 0 and offset 2
	page1, total, err := st.ListTaskLogsPage(task.ID, 2, 0)
	if err != nil || total != 5 || len(page1) != 2 {
		t.Fatalf("ListTaskLogsPage p1: len=%d total=%d err=%v", len(page1), total, err)
	}
	page2, total, err := st.ListTaskLogsPage(task.ID, 2, 2)
	if err != nil || total != 5 || len(page2) != 2 || page2[0].ID >= page1[1].ID {
		t.Fatalf("ListTaskLogsPage p2: len=%d total=%d err=%v", len(page2), total, err)
	}

	// Retention 0 and -1 should not delete anything
	if deleted, err := st.PruneTaskLogs(0); err != nil || deleted != 0 {
		t.Fatalf("PruneTaskLogs(0): deleted=%d err=%v", deleted, err)
	}
	if deleted, err := st.PruneTaskLogs(-1); err != nil || deleted != 0 {
		t.Fatalf("PruneTaskLogs(-1): deleted=%d err=%v", deleted, err)
	}

	// Retention 31 should delete the 2 logs older than 31 days
	deleted, err := st.PruneTaskLogs(31)
	if err != nil || deleted != 2 {
		t.Fatalf("PruneTaskLogs(31): expected 2 deleted, got %d err=%v", deleted, err)
	}
	_, remaining, err := st.ListTaskLogsPage(task.ID, 10, 0)
	if err != nil || remaining != 3 {
		t.Fatalf("expected 3 remaining logs, got %d err=%v", remaining, err)
	}

	// SaveSettings persists -1 and 0 properly
	cfg.LogRetentionDays = -1
	cfg.MaxConcurrentTasks = 7
	cfg.MaxConcurrentBrowserTasks = 3
	cfg.MaxConcurrentBunTasks = 4
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings(-1): %v", err)
	}
	gotCfg, err := st.GetSettings()
	if err != nil || gotCfg.LogRetentionDays != -1 || gotCfg.MaxConcurrentTasks != 7 || gotCfg.MaxConcurrentBrowserTasks != 3 || gotCfg.MaxConcurrentBunTasks != 4 {
		t.Fatalf("expected LogRetentionDays=-1 and concurrency 7/3/4, got %+v err=%v", gotCfg, err)
	}
	// Invalid <=0 concurrency limits fall back to defaults
	cfg.MaxConcurrentTasks = 0
	cfg.MaxConcurrentBrowserTasks = 0
	cfg.MaxConcurrentBunTasks = -2
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings(0): %v", err)
	}
	gotCfg, err = st.GetSettings()
	if err != nil || gotCfg.MaxConcurrentTasks != DefaultMaxConcurrentTasks || gotCfg.MaxConcurrentBrowserTasks != DefaultMaxConcurrentBrowserTasks || gotCfg.MaxConcurrentBunTasks != DefaultMaxConcurrentBunTasks {
		t.Fatalf("expected default concurrency limits (%d/%d/%d), got %d/%d/%d err=%v",
			DefaultMaxConcurrentTasks, DefaultMaxConcurrentBrowserTasks, DefaultMaxConcurrentBunTasks,
			gotCfg.MaxConcurrentTasks, gotCfg.MaxConcurrentBrowserTasks, gotCfg.MaxConcurrentBunTasks, err)
	}
}

func TestStoreCASOptimisticLocking(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// 1. Profile
	p := Profile{Name: "cas-profile"}
	if err := st.CreateProfile(&p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	staleP := p
	time.Sleep(2 * time.Millisecond)
	p.Description = "v2"
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if err := st.UpdateProfile(&staleP); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale profile, got %v", err)
	}
	zeroP := p
	zeroP.UpdatedAt = time.Time{}
	if err := st.UpdateProfile(&zeroP); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for zero UpdatedAt profile, got %v", err)
	}
	missingP := p
	missingP.ID = 99999
	if err := st.UpdateProfile(&missingP); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing profile, got %v", err)
	}

	// 2. CookieSource
	cs := CookieSource{Name: "cas-cs", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatalf("CreateCookieSource: %v", err)
	}
	staleCS := cs
	time.Sleep(2 * time.Millisecond)
	cs.Description = "v2"
	if err := st.UpdateCookieSource(&cs); err != nil {
		t.Fatalf("UpdateCookieSource: %v", err)
	}
	if err := st.UpdateCookieSource(&staleCS); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale cookie source, got %v", err)
	}

	// 3. Env
	env := Env{Name: "cas-env", Vars: map[string]string{"K": "V"}}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}
	staleEnv := env
	time.Sleep(2 * time.Millisecond)
	env.Description = "v2"
	if err := st.UpdateEnv(&env); err != nil {
		t.Fatalf("UpdateEnv: %v", err)
	}
	if err := st.UpdateEnv(&staleEnv); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale env, got %v", err)
	}

	// 4. Assertion
	as := Assertion{Name: "cas-assertion", StatusCodes: "200"}
	if err := st.CreateAssertion(&as); err != nil {
		t.Fatalf("CreateAssertion: %v", err)
	}
	staleAs := as
	time.Sleep(2 * time.Millisecond)
	as.Description = "v2"
	if err := st.UpdateAssertion(&as); err != nil {
		t.Fatalf("UpdateAssertion: %v", err)
	}
	if err := st.UpdateAssertion(&staleAs); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale assertion, got %v", err)
	}

	// 5. Template
	tpl := Template{Name: "cas-tpl", Type: "js", Script: "return 0;"}
	if err := st.CreateTemplate(&tpl); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	staleTpl := tpl
	time.Sleep(2 * time.Millisecond)
	tpl.Note = "v2"
	if err := st.UpdateTemplate(&tpl); err != nil {
		t.Fatalf("UpdateTemplate: %v", err)
	}
	if err := st.UpdateTemplate(&staleTpl); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale template, got %v", err)
	}
	dupTpl := Template{Name: "cas-tpl", Type: "js", Script: "return 1;"}
	if err := st.CreateTemplate(&dupTpl); !errors.Is(err, ErrDuplicateName) {
		t.Fatalf("expected ErrDuplicateName for duplicate template name, got %v", err)
	}
	byName, err := st.GetTemplateByName("cas-tpl")
	if err != nil || byName.ID != tpl.ID {
		t.Fatalf("GetTemplateByName: got %+v err=%v (want id=%d)", byName, err, tpl.ID)
	}

	// 6. Task
	task := Task{Name: "cas-task", ProfileID: p.ID, URL: "https://example.com"}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	staleTask := task
	time.Sleep(2 * time.Millisecond)
	task.Note = "v2"
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if err := st.UpdateTask(&staleTask); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale task, got %v", err)
	}
}

func TestFormatDotEnvMergeTaskEnvAndSelfCookieCache(t *testing.T) {
	input := map[string]string{
		"PLAIN":     "abc123",
		"EMPTY":     "",
		"SPACES":    "hello world",
		"HASH":      "val # not comment",
		"MULTILINE": "line1\nline2\"q\\s",
	}
	formatted := FormatDotEnv(input)
	parsed, err := ParseDotEnv(formatted)
	if err != nil {
		t.Fatalf("ParseDotEnv(FormatDotEnv): %v\nformatted:\n%s", err, formatted)
	}
	for k, want := range input {
		if parsed[k] != want {
			t.Fatalf("round-trip mismatch for %s: got %q, want %q", k, parsed[k], want)
		}
	}

	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := Task{
		Name:      "merge-env-task",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    "return 0;",
		Env:       "# comment\nFOO=old\nKEEP=yes\n",
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	origUpdatedAt := task.UpdatedAt

	time.Sleep(5 * time.Millisecond)
	if err := st.MergeTaskEnv(task.ID, map[string]string{
		"FOO": "new",
		"BAR": "hello world",
	}); err != nil {
		t.Fatalf("MergeTaskEnv: %v", err)
	}

	got, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if !got.UpdatedAt.After(origUpdatedAt) {
		t.Fatalf("expected updated_at advanced after MergeTaskEnv (orig=%v, got=%v)", origUpdatedAt, got.UpdatedAt)
	}
	if err := st.UpdateTask(&task); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict when updating with pre-MergeTaskEnv updated_at, got %v", err)
	}
	gotEnv, err := ParseDotEnv(got.Env)
	if err != nil {
		t.Fatalf("ParseDotEnv(got.Env): %v", err)
	}
	if gotEnv["FOO"] != "new" || gotEnv["KEEP"] != "yes" || gotEnv["BAR"] != "hello world" {
		t.Fatalf("unexpected merged env: %+v", gotEnv)
	}

	// Self-managed cookie cache (negative source ID) updates updated_at and should not be marked stale.
	time.Sleep(5 * time.Millisecond)
	if err := st.SetTaskCookieCache(task.ID, -1, `{"cookies":{}}`); err != nil {
		t.Fatalf("SetTaskCookieCache(-1): %v", err)
	}
	gotAfterCookie, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask after cookie cache: %v", err)
	}
	if !gotAfterCookie.UpdatedAt.After(got.UpdatedAt) {
		t.Fatalf("expected updated_at advanced after SetTaskCookieCache (prev=%v, got=%v)", got.UpdatedAt, gotAfterCookie.UpdatedAt)
	}
	if err := st.MarkTaskCookieCacheStale(task.ID); err != nil {
		t.Fatalf("MarkTaskCookieCacheStale: %v", err)
	}
	csID, _, stale, err := st.GetTaskCookieCache(task.ID)
	if err != nil {
		t.Fatalf("GetTaskCookieCache: %v", err)
	}
	if csID != -1 || stale {
		t.Fatalf("expected csID=-1 and stale=false, got csID=%d stale=%v", csID, stale)
	}

	if err := st.DeleteTaskEnvKeys(task.ID, []string{"BAR"}); err != nil {
		t.Fatalf("DeleteTaskEnvKeys: %v", err)
	}
	gotAfterDelete, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask after DeleteTaskEnvKeys: %v", err)
	}
	gotEnvAfterDelete, err := ParseDotEnv(gotAfterDelete.Env)
	if err != nil {
		t.Fatalf("ParseDotEnv after delete: %v", err)
	}
	if _, exists := gotEnvAfterDelete["BAR"]; exists {
		t.Fatalf("expected BAR to be deleted, got %+v", gotEnvAfterDelete)
	}
	if gotEnvAfterDelete["FOO"] != "new" || gotEnvAfterDelete["KEEP"] != "yes" {
		t.Fatalf("unexpected env after delete: %+v", gotEnvAfterDelete)
	}
}

func TestPruneTaskLogsWithScreenshots(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	profiles, _ := st.ListProfiles()
	task := Task{
		Name:      "prune-shots",
		URL:       "https://example.com",
		ProfileID: profiles[0].ID,
		CronExpr:  "0 8 * * *",
		Enabled:   false,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	oldWithShot := TaskLog{TaskID: task.ID, Status: "success", TriggeredBy: "cron", Screenshot: "old_shot.png"}
	oldNoShot := TaskLog{TaskID: task.ID, Status: "success", TriggeredBy: "cron"}
	recentWithShot := TaskLog{TaskID: task.ID, Status: "success", TriggeredBy: "cron", Screenshot: "recent_shot.png"}
	for _, l := range []*TaskLog{&oldWithShot, &oldNoShot, &recentWithShot} {
		if err := st.InsertTaskLog(l); err != nil {
			t.Fatalf("InsertTaskLog: %v", err)
		}
	}

	oldTime := time.Now().UTC().AddDate(0, 0, -10)
	for _, id := range []int64{oldWithShot.ID, oldNoShot.ID} {
		if _, err := st.db.Exec(`UPDATE task_logs SET created_at = ? WHERE id = ?`, oldTime, id); err != nil {
			t.Fatalf("backdate log %d: %v", id, err)
		}
	}

	deleted, files, err := st.PruneTaskLogsWithScreenshots(7)
	if err != nil {
		t.Fatalf("PruneTaskLogsWithScreenshots: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected 2 deleted logs, got %d", deleted)
	}
	if len(files) != 1 || files[0] != "old_shot.png" {
		t.Fatalf("expected [old_shot.png], got %v", files)
	}

	remainingShots, err := st.ListTaskLogScreenshots(task.ID)
	if err != nil {
		t.Fatalf("ListTaskLogScreenshots: %v", err)
	}
	if len(remainingShots) != 1 || remainingShots[0] != "recent_shot.png" {
		t.Fatalf("expected remaining [recent_shot.png], got %v", remainingShots)
	}
}

func TestDatabaseStatsAndVacuum(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Create and delete rows to generate free pages in SQLite.
	if _, err := st.db.Exec(`CREATE TABLE tmp_vacuum_test (id INTEGER PRIMARY KEY, pad TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	big := strings.Repeat("x", 2048)
	for i := 0; i < 100; i++ {
		if _, err := st.db.Exec(`INSERT INTO tmp_vacuum_test (pad) VALUES (?)`, big); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	if _, err := st.db.Exec(`DROP TABLE tmp_vacuum_test`); err != nil {
		t.Fatalf("drop table: %v", err)
	}

	before, err := st.GetDatabaseStats()
	if err != nil {
		t.Fatalf("GetDatabaseStats before: %v", err)
	}
	if before.PageSize <= 0 || before.PageCount <= 0 || before.TotalSizeBytes <= 0 {
		t.Fatalf("unexpected stats before vacuum: %+v", before)
	}
	if before.FreelistCount == 0 || before.ReclaimableBytes == 0 {
		t.Fatalf("expected non-zero freelist/reclaimable bytes after drop, got %+v", before)
	}

	after, reclaimed, err := st.VacuumDatabase()
	if err != nil {
		t.Fatalf("VacuumDatabase: %v", err)
	}
	if after.FreelistCount != 0 || after.ReclaimableBytes != 0 {
		t.Fatalf("expected 0 freelist after vacuum, got %+v", after)
	}
	if after.TotalSizeBytes >= before.TotalSizeBytes {
		t.Fatalf("expected total size to shrink after vacuum: before=%d after=%d", before.TotalSizeBytes, after.TotalSizeBytes)
	}
	if reclaimed <= 0 {
		t.Fatalf("expected positive reclaimed bytes, got %d", reclaimed)
	}
}

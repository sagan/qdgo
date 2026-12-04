package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
)

func TestGetTaskLogScreenshotTool(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	dataDir := t.TempDir()
	r := runner.NewRunner(st, notify.NewTelegramNotifier())
	r.SetDataDir(dataDir)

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
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x05}
	shotName := "task_1_mcp.png"
	if err := os.WriteFile(filepath.Join(shotsDir, shotName), pngBytes, 0o644); err != nil {
		t.Fatalf("write screenshot: %v", err)
	}

	logWithShot := store.TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: p.Name,
		Status:      "success",
		HTTPStatus:  200,
		Screenshot:  shotName,
		TriggeredBy: "mcp",
	}
	if err := st.InsertTaskLog(&logWithShot); err != nil {
		t.Fatalf("InsertTaskLog with shot: %v", err)
	}

	logWithoutShot := store.TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: p.Name,
		Status:      "success",
		HTTPStatus:  200,
		TriggeredBy: "mcp",
	}
	if err := st.InsertTaskLog(&logWithoutShot); err != nil {
		t.Fatalf("InsertTaskLog without shot: %v", err)
	}

	srv := NewMCPServer(Dependencies{
		Store:   st,
		Runner:  r,
		Version: "test",
	})

	tool := srv.GetTool("get_task_log_screenshot")
	if tool == nil {
		t.Fatalf("expected get_task_log_screenshot tool to be registered")
	}

	// 1. Valid screenshot
	res, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      "get_task_log_screenshot",
			Arguments: map[string]any{"id": float64(logWithShot.ID)},
		},
	})
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success result, got error: %+v", res.Content)
	}
	var gotImage *mcp.ImageContent
	for _, c := range res.Content {
		if img, ok := c.(mcp.ImageContent); ok {
			gotImage = &img
			break
		}
	}
	if gotImage == nil {
		t.Fatalf("expected ImageContent in result, got %+v", res.Content)
	}
	if gotImage.MIMEType != "image/png" {
		t.Fatalf("expected image/png, got %q", gotImage.MIMEType)
	}
	decoded, err := base64.StdEncoding.DecodeString(gotImage.Data)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	if string(decoded) != string(pngBytes) {
		t.Fatalf("unexpected image bytes")
	}

	// 2. Log without screenshot returns tool error
	res2, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      "get_task_log_screenshot",
			Arguments: map[string]any{"id": float64(logWithoutShot.ID)},
		},
	})
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if !res2.IsError {
		t.Fatalf("expected IsError for log without screenshot")
	}
}

func callMCPTool(t *testing.T, srv *server.MCPServer, name string, args map[string]any) map[string]any {
	t.Helper()
	tool := srv.GetTool(name)
	if tool == nil {
		t.Fatalf("expected tool %q to be registered", name)
	}
	res, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      name,
			Arguments: args,
		},
	})
	if err != nil {
		t.Fatalf("tool %q handler err: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("tool %q returned error: %+v", name, res.Content)
	}
	if len(res.Content) == 0 {
		return map[string]any{}
	}
	tc, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("tool %q expected TextContent, got %T", name, res.Content[0])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(tc.Text), &out); err != nil {
		// Might be an array; wrap or return nil
		return map[string]any{"_raw": tc.Text}
	}
	return out
}

func TestMCPFrontendParityTools(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	r := runner.NewRunner(st, notify.NewTelegramNotifier())
	r.SetDataDir(t.TempDir())
	srv := NewMCPServer(Dependencies{
		Store:   st,
		Runner:  r,
		Version: "test",
	})

	// Verify all expected tools are registered
	expectedTools := []string{
		"list_tls_profiles",
		"list_profiles", "create_profile", "update_profile", "delete_profile", "test_profile_proxy",
		"list_cookie_sources", "create_cookie_source", "update_cookie_source", "delete_cookie_source", "test_cookie_source",
		"list_cookie_store_entries", "add_cookie_store_entry", "update_cookie_store_entry", "delete_cookie_store_entry", "delete_cookie_store_domain", "import_cookie_store_entries",
		"inspect_cloudcookie_slots",
		"list_envs", "create_env", "update_env", "delete_env",
		"list_assertions", "create_assertion", "update_assertion", "delete_assertion",
		"list_templates", "create_template", "update_template", "delete_template", "import_qd_template", "list_qd_repo",
		"list_tasks", "get_task", "create_task", "update_task", "delete_task",
		"get_task_cached_cookie", "clear_task_cached_cookie",
		"run_task", "run_tasks_batch", "get_batch_run_status", "batch_tasks",
		"list_saved_filters", "create_saved_filter", "delete_saved_filter",
		"list_task_logs", "get_task_log", "get_task_log_screenshot", "clear_task_logs",
		"get_settings", "update_settings", "test_telegram", "test_browser_cdp", "detect_bun", "download_bun", "list_ai_models", "test_ai_model",
	}
	for _, name := range expectedTools {
		if srv.GetTool(name) == nil {
			t.Fatalf("expected MCP tool %q to be registered", name)
		}
	}

	// 1. Cookie source create, update, test, import, update entry, delete domain
	csResp := callMCPTool(t, srv, "create_cookie_source", map[string]any{
		"name": "store1",
		"type": "cookie_store",
	})
	csID := int64(csResp["id"].(float64))

	updCS := callMCPTool(t, srv, "update_cookie_source", map[string]any{
		"id":          float64(csID),
		"description": "updated desc",
	})
	if updCS["description"] != "updated desc" {
		t.Fatalf("expected updated description, got %v", updCS["description"])
	}

	testCS := callMCPTool(t, srv, "test_cookie_source", map[string]any{"id": float64(csID)})
	if testCS["ok"] != true || testCS["type"] != "cookie_store" {
		t.Fatalf("unexpected test_cookie_source result: %+v", testCS)
	}

	impCS := callMCPTool(t, srv, "import_cookie_store_entries", map[string]any{
		"cookie_source_id": float64(csID),
		"target":           "https://example.com/app",
		"content":          "sid=abc123; theme=dark",
	})
	if int(impCS["imported"].(float64)) != 2 || impCS["format"] != "header" {
		t.Fatalf("unexpected import result: %+v", impCS)
	}

	entries, err := st.ListCookieStoreEntries(csID)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 cookie entries, got %d (err=%v)", len(entries), err)
	}
	updEntry := callMCPTool(t, srv, "update_cookie_store_entry", map[string]any{
		"cookie_source_id": float64(csID),
		"entry_id":         float64(entries[0].ID),
		"domain":           entries[0].Domain,
		"name":             entries[0].Name,
		"value":            "new_val",
		"http_only":        true,
	})
	if updEntry["value"] != "new_val" || updEntry["http_only"] != true {
		t.Fatalf("unexpected update_cookie_store_entry result: %+v", updEntry)
	}

	delDom := callMCPTool(t, srv, "delete_cookie_store_domain", map[string]any{
		"cookie_source_id": float64(csID),
		"domain":           "example.com",
	})
	if int(delDom["deleted"].(float64)) != 2 {
		t.Fatalf("expected 2 deleted cookies for domain, got %+v", delDom)
	}

	// 2. Assertion update
	aResp := callMCPTool(t, srv, "create_assertion", map[string]any{
		"name":         "a1",
		"status_codes": "200",
	})
	aID := int64(aResp["id"].(float64))
	updA := callMCPTool(t, srv, "update_assertion", map[string]any{
		"id":         float64(aID),
		"body_regex": "ok",
	})
	if updA["body_regex"] != "ok" || updA["status_codes"] != "200" {
		t.Fatalf("unexpected update_assertion result: %+v", updA)
	}

	// 3. QD template import (content)
	harContent := `[{"request":{"method":"GET","url":"https://example.com/checkin"}}]`
	qdResp := callMCPTool(t, srv, "import_qd_template", map[string]any{
		"source_type": "content",
		"content":     harContent,
		"name":        "QD Sample",
	})
	if qdResp["script"] == "" {
		t.Fatalf("expected non-empty converted script from import_qd_template: %+v", qdResp)
	}

	// 4. Tasks: cached cookie, batch_tasks, batch run status
	p := &store.Profile{Name: "p_mcp", TLSProfile: "chrome_120"}
	if err := st.CreateProfile(p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	t1Resp := callMCPTool(t, srv, "create_task", map[string]any{
		"name":       "task1",
		"profile_id": float64(p.ID),
		"url":        "https://example.com/1",
	})
	t1ID := int64(t1Resp["id"].(float64))

	if err := st.SetTaskCookieCache(t1ID, csID, `{"example.com":{"sid":"xyz"}}`); err != nil {
		t.Fatalf("SetTaskCookieCache: %v", err)
	}
	ccResp := callMCPTool(t, srv, "get_task_cached_cookie", map[string]any{"id": float64(t1ID)})
	if ccResp["has_cached_cookie"] != true {
		t.Fatalf("expected has_cached_cookie=true, got %+v", ccResp)
	}
	callMCPTool(t, srv, "clear_task_cached_cookie", map[string]any{"id": float64(t1ID)})
	ccResp2 := callMCPTool(t, srv, "get_task_cached_cookie", map[string]any{"id": float64(t1ID)})
	if ccResp2["has_cached_cookie"] != false {
		t.Fatalf("expected has_cached_cookie=false after clear, got %+v", ccResp2)
	}

	batchResp := callMCPTool(t, srv, "batch_tasks", map[string]any{
		"task_ids": []any{float64(t1ID)},
		"action":   "add_tag",
		"tag":      "daily",
	})
	if int(batchResp["updated"].(float64)) != 1 {
		t.Fatalf("expected updated=1, got %+v", batchResp)
	}

	statusResp := callMCPTool(t, srv, "get_batch_run_status", map[string]any{})
	if _, ok := statusResp["pending"]; !ok {
		t.Fatalf("expected pending field in get_batch_run_status, got %+v", statusResp)
	}

	// 5. Saved filters
	sfResp := callMCPTool(t, srv, "create_saved_filter", map[string]any{
		"name":         "my filter",
		"query_string": "tag:daily",
	})
	sfID := int64(sfResp["id"].(float64))
	callMCPTool(t, srv, "list_saved_filters", map[string]any{})
	callMCPTool(t, srv, "delete_saved_filter", map[string]any{"id": float64(sfID)})

	// 6. Logs: get_task_log, list_task_logs(page), clear_task_logs
	logEntry := store.TaskLog{
		TaskID:      t1ID,
		TaskName:    "task1",
		ProfileName: p.Name,
		Status:      "success",
		HTTPStatus:  200,
		TriggeredBy: "mcp",
	}
	if err := st.InsertTaskLog(&logEntry); err != nil {
		t.Fatalf("InsertTaskLog: %v", err)
	}
	gotLog := callMCPTool(t, srv, "get_task_log", map[string]any{"id": float64(logEntry.ID)})
	if gotLog["task_name"] != "task1" {
		t.Fatalf("unexpected get_task_log result: %+v", gotLog)
	}
	pageLogs := callMCPTool(t, srv, "list_task_logs", map[string]any{"page": float64(1), "limit": float64(10)})
	if int(pageLogs["total"].(float64)) != 1 {
		t.Fatalf("expected total=1 in paged logs, got %+v", pageLogs)
	}
	callMCPTool(t, srv, "clear_task_logs", map[string]any{"task_id": float64(t1ID)})
	pageLogsAfter := callMCPTool(t, srv, "list_task_logs", map[string]any{"page": float64(1), "limit": float64(10)})
	if int(pageLogsAfter["total"].(float64)) != 0 {
		t.Fatalf("expected total=0 after clear_task_logs, got %+v", pageLogsAfter)
	}

	// 7. Settings & detect_bun
	callMCPTool(t, srv, "detect_bun", map[string]any{})
	updSettings := callMCPTool(t, srv, "update_settings", map[string]any{
		"bun_path": "/usr/local/bin/bun",
	})
	if updSettings["bun_path"] != "/usr/local/bin/bun" {
		t.Fatalf("expected bun_path to be updated, got %+v", updSettings["bun_path"])
	}
}

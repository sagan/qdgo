package mcpserver

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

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

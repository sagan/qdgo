package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sagan/qdgo/internal/store"
)

type TelegramNotifier struct {
	httpClient *http.Client
}

func NewTelegramNotifier() *TelegramNotifier {
	return &TelegramNotifier{
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (n *TelegramNotifier) ShouldNotify(taskPolicy string, globalMode string, succeeded bool) bool {
	mode := taskPolicy
	if mode == "" || mode == "inherit" {
		mode = globalMode
	}
	switch mode {
	case "always":
		return true
	case "on_failure":
		return !succeeded
	case "never":
		return false
	default:
		return !succeeded
	}
}

func (n *TelegramNotifier) Send(ctx context.Context, cfg store.Settings, text string) error {
	token := strings.TrimSpace(cfg.TelegramBotToken)
	chatID := strings.TrimSpace(cfg.TelegramChatID)
	if token == "" || chatID == "" {
		return fmt.Errorf("telegram bot token and chat id are required")
	}
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := n.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("telegram request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("telegram api status %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

func FormatCheckInMessage(logEntry store.TaskLog, taskURL string) string {
	icon := "✅"
	if logEntry.Status != "success" {
		icon = "❌"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s qdgo Check-in %s\n", icon, strings.ToUpper(logEntry.Status))
	fmt.Fprintf(&b, "Task: %s\n", logEntry.TaskName)
	fmt.Fprintf(&b, "Profile: %s\n", logEntry.ProfileName)
	fmt.Fprintf(&b, "URL: %s\n", taskURL)
	if logEntry.HTTPStatus > 0 {
		fmt.Fprintf(&b, "HTTP: %d (%dms, %d cookies)\n", logEntry.HTTPStatus, logEntry.DurationMs, logEntry.CookiesUsed)
	}
	if logEntry.Message != "" {
		fmt.Fprintf(&b, "Detail: %s\n", logEntry.Message)
	}
	return strings.TrimSpace(b.String())
}

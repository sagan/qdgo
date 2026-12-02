package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sagan/qdgo/internal/store"
)

const (
	maxOCRBodyBytes      = 20 << 20 // 20 MiB
	maxAIResponseBytes   = 2 << 20  // 2 MiB
	defaultOCRPromptSys  = "You are an OCR engine. Extract and return ONLY the text or captcha characters visible in the image. Do not include any explanation, markdown formatting, quotes, or extra text."
	defaultOCRPromptUser = "Recognize and output only the text in this image."
)

// ListAIModels queries an OpenAI-compatible /models endpoint and returns sorted model IDs.
func ListAIModels(ctx context.Context, baseURL, apiToken string) ([]string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, errors.New("AI Base URL is required")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("build models request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(apiToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request models failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAIResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read models response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("models API returned HTTP %d: %s", resp.StatusCode, extractAIErrorMessage(body))
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse models response: %w", err)
	}

	seen := make(map[string]struct{}, len(parsed.Data))
	models := make([]string, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	sort.Strings(models)
	return models, nil
}

// TestAIModel sends a minimal chat completion request to verify the model is reachable and working.
func TestAIModel(ctx context.Context, baseURL, apiToken, modelID string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "", errors.New("AI Base URL is required")
	}
	model := strings.TrimSpace(modelID)
	if model == "" {
		return "", errors.New("Model ID is required")
	}

	payload := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "Reply with OK"},
		},
		"max_tokens": 16,
	}
	return callAIChatCompletions(ctx, base, strings.TrimSpace(apiToken), payload)
}

// PerformAIOCR sends an image (data URL or HTTP URL) to a multimodal OpenAI-compatible model for OCR.
func PerformAIOCR(ctx context.Context, baseURL, apiToken, modelID, imageURL string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" || strings.TrimSpace(modelID) == "" {
		return "", errors.New("AI OCR is not configured: please set AI Base URL and Model ID in Settings")
	}
	model := strings.TrimSpace(modelID)

	payload := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{
				"role":    "system",
				"content": defaultOCRPromptSys,
			},
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "text",
						"text": defaultOCRPromptUser,
					},
					{
						"type": "image_url",
						"image_url": map[string]any{
							"url": imageURL,
						},
					},
				},
			},
		},
		"temperature": 0,
	}
	return callAIChatCompletions(ctx, base, strings.TrimSpace(apiToken), payload)
}

func callAIChatCompletions(ctx context.Context, baseURL, apiToken string, payload map[string]any) (string, error) {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal AI request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(rawReq))
	if err != nil {
		return "", fmt.Errorf("build AI request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+apiToken)
	}

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("AI API request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAIResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read AI response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("AI API returned HTTP %d: %s", resp.StatusCode, extractAIErrorMessage(body))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("parse AI response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("AI API returned no choices")
	}
	content := extractChoiceText(parsed.Choices[0].Message.Content)
	return strings.TrimSpace(content), nil
}

func extractChoiceText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, part := range v {
			m, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if txt, ok := m["text"].(string); ok {
				sb.WriteString(txt)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

func extractAIErrorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if parsed.Error.Message != "" {
			return parsed.Error.Message
		}
		if parsed.Message != "" {
			return parsed.Message
		}
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	if msg == "" {
		return "empty response"
	}
	return msg
}

type localOCRServer struct {
	listener  net.Listener
	server    *http.Server
	token     string
	baseURL   string
	closeOnce sync.Once
}

func startLocalOCRServer(ctx context.Context, getSettings func() (store.Settings, error)) (*localOCRServer, error) {
	tokBytes := make([]byte, 16)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, fmt.Errorf("generate OCR token: %w", err)
	}
	token := hex.EncodeToString(tokBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen OCR server: %w", err)
	}

	s := &localOCRServer{
		listener: ln,
		token:    token,
		baseURL:  "http://" + ln.Addr().String() + "/ocr?token=" + token,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ocr", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		gotToken := r.URL.Query().Get("token")
		if subtle.ConstantTimeCompare([]byte(gotToken), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, maxOCRBodyBytes+1))
		if err != nil {
			http.Error(w, "failed to read request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if len(body) > maxOCRBodyBytes {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if len(bytes.TrimSpace(body)) == 0 {
			http.Error(w, "empty request body", http.StatusBadRequest)
			return
		}

		imageURL, err := resolveOCRImageInput(r.Context(), r.Header.Get("Content-Type"), body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		cfg, err := getSettings()
		if err != nil {
			http.Error(w, "failed to load settings: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if strings.TrimSpace(cfg.AIBaseURL) == "" || strings.TrimSpace(cfg.AIModelID) == "" {
			http.Error(w, "AI OCR is not configured: please set AI Base URL and Model ID in Settings", http.StatusServiceUnavailable)
			return
		}

		text, err := PerformAIOCR(r.Context(), cfg.AIBaseURL, cfg.AIAPIToken, cfg.AIModelID, imageURL)
		if err != nil {
			http.Error(w, "OCR failed: "+err.Error(), http.StatusBadGateway)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, text)
	})

	s.server = &http.Server{Handler: mux}
	go func() {
		_ = s.server.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		s.Close()
	}()

	return s, nil
}

func (s *localOCRServer) URL() string {
	if s == nil {
		return ""
	}
	return s.baseURL
}

func (s *localOCRServer) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		_ = s.server.Close()
		_ = s.listener.Close()
	})
}

// resolveOCRImageInput normalizes raw binary image bytes, base64 image data, data URLs,
// or HTTP(S) image URLs into a data URL (or fallback HTTP URL) suitable for multimodal LLM input.
func resolveOCRImageInput(ctx context.Context, contentType string, body []byte) (string, error) {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "image/") || isImageBytes(body) {
		mimeType := normalizeImageMime(ct, body)
		return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(body), nil
	}

	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		dataURL, err := fetchImageAsDataURL(ctx, trimmed)
		if err == nil {
			return dataURL, nil
		}
		// Fall back to passing the URL directly in case the LLM provider can reach it.
		return trimmed, nil
	}

	if strings.HasPrefix(trimmed, "data:") {
		commaIdx := strings.IndexByte(trimmed, ',')
		if commaIdx < 0 {
			return "", errors.New("invalid data URL: missing comma")
		}
		meta := trimmed[5:commaIdx]
		dataPart := trimmed[commaIdx+1:]
		if strings.Contains(meta, ";base64") {
			mimeType := strings.TrimSuffix(meta, ";base64")
			if mimeType == "" {
				if decoded, err := decodeBase64Flexible(dataPart); err == nil && len(decoded) > 0 {
					mimeType = normalizeImageMime("", decoded)
				} else {
					mimeType = "image/png"
				}
			}
			cleanB64 := strings.Map(func(r rune) rune {
				if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
					return -1
				}
				return r
			}, dataPart)
			return "data:" + mimeType + ";base64," + cleanB64, nil
		}
		return trimmed, nil
	}

	if decoded, err := decodeBase64Flexible(trimmed); err == nil && len(decoded) > 0 {
		mimeType := normalizeImageMime("", decoded)
		return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(decoded), nil
	}

	return "", errors.New("unsupported OCR request body: expected image URL, data URL, base64 string, or binary image")
}

func decodeBase64Flexible(s string) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if cleaned == "" {
		return nil, errors.New("empty base64")
	}
	if b, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(cleaned); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(cleaned); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(cleaned)
}

func isImageBytes(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	if strings.HasPrefix(http.DetectContentType(data), "image/") {
		return true
	}
	// Check SVG/BMP/TIFF/ICO magic bytes not always covered by DetectContentType
	if bytes.HasPrefix(data, []byte("BM")) ||
		bytes.HasPrefix(data, []byte("II*\x00")) ||
		bytes.HasPrefix(data, []byte("MM\x00*")) ||
		bytes.HasPrefix(data, []byte{0x00, 0x00, 0x01, 0x00}) {
		return true
	}
	return false
}

func normalizeImageMime(contentType string, data []byte) string {
	if idx := strings.IndexByte(contentType, ';'); idx >= 0 {
		contentType = strings.TrimSpace(contentType[:idx])
	}
	if strings.HasPrefix(contentType, "image/") {
		return contentType
	}
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") {
		return detected
	}
	if bytes.HasPrefix(data, []byte("BM")) {
		return "image/bmp"
	}
	if bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")) {
		return "image/tiff"
	}
	return "image/png"
}

func fetchImageAsDataURL(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetch image HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOCRBodyBytes))
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("empty image response")
	}
	mimeType := normalizeImageMime(strings.ToLower(resp.Header.Get("Content-Type")), data)
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sagan/qdgo/internal/store"
)

// 1x1 transparent PNG
var testPNGBytes, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")

func newMockOpenAIServer(t *testing.T, expectedModel string, ocrReply string, lastImageURL *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`))
			return
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if expectedModel != "" && req.Model != expectedModel {
				http.Error(w, "unexpected model: "+req.Model, http.StatusBadRequest)
				return
			}
			if lastImageURL != nil {
				for _, m := range req.Messages {
					if parts, ok := m.Content.([]any); ok {
						for _, p := range parts {
							if pm, ok := p.(map[string]any); ok && pm["type"] == "image_url" {
								if iu, ok := pm["image_url"].(map[string]any); ok {
									if u, ok := iu["url"].(string); ok {
										*lastImageURL = u
									}
								}
							}
						}
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": ocrReply}},
				},
			})
			return
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestListAndTestAIModels(t *testing.T) {
	srv := newMockOpenAIServer(t, "gpt-4o", "OK", nil)
	defer srv.Close()

	models, err := ListAIModels(context.Background(), srv.URL+"/v1", "tok123")
	if err != nil {
		t.Fatalf("ListAIModels failed: %v", err)
	}
	if len(models) != 2 || models[0] != "gpt-4o" || models[1] != "gpt-4o-mini" {
		t.Fatalf("unexpected models: %v", models)
	}

	reply, err := TestAIModel(context.Background(), srv.URL+"/v1", "tok123", "gpt-4o")
	if err != nil {
		t.Fatalf("TestAIModel failed: %v", err)
	}
	if reply != "OK" {
		t.Fatalf("expected OK, got %q", reply)
	}
}

func TestLocalOCRServer_AllInputFormats(t *testing.T) {
	var lastImageURL string
	aiSrv := newMockOpenAIServer(t, "gpt-4o", "AB12", &lastImageURL)
	defer aiSrv.Close()

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNGBytes)
	}))
	defer imgSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ocrSrv, err := startLocalOCRServer(ctx, func() (store.Settings, error) {
		return store.Settings{
			AIBaseURL:  aiSrv.URL + "/v1",
			AIAPIToken: "secret",
			AIModelID:  "gpt-4o",
		}, nil
	})
	if err != nil {
		t.Fatalf("startLocalOCRServer failed: %v", err)
	}
	defer ocrSrv.Close()

	// 1. Unauthorized without token
	resp, err := http.Post(strings.Split(ocrSrv.URL(), "?")[0], "text/plain", strings.NewReader("abc"))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 2. Method not allowed for GET
	resp, err = http.Get(ocrSrv.URL())
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", resp.StatusCode)
	}

	expectedDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testPNGBytes)
	b64Str := base64.StdEncoding.EncodeToString(testPNGBytes)

	cases := []struct {
		name   string
		method string
		body   []byte
	}{
		{name: "image_url_post", method: http.MethodPost, body: []byte(imgSrv.URL + "/captcha.png")},
		{name: "data_url_put", method: http.MethodPut, body: []byte(expectedDataURL)},
		{name: "binary_png_post", method: http.MethodPost, body: testPNGBytes},
		{name: "base64_post", method: http.MethodPost, body: []byte(b64Str)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lastImageURL = ""
			req, err := http.NewRequest(tc.method, ocrSrv.URL(), bytes.NewReader(tc.body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer resp.Body.Close()
			out, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(out))
			}
			if string(out) != "AB12" {
				t.Fatalf("expected AB12, got %q", string(out))
			}
			if lastImageURL != expectedDataURL {
				t.Fatalf("expected data URL %q, got %q", expectedDataURL, lastImageURL)
			}
		})
	}
}

func TestRunJSTask_OCRURL(t *testing.T) {
	var lastImageURL string
	aiSrv := newMockOpenAIServer(t, "gpt-4o", "XYZ9", &lastImageURL)
	defer aiSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg, _ := st.GetSettings()
	cfg.AIBaseURL = aiSrv.URL + "/v1"
	cfg.AIModelID = "gpt-4o"
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	r := NewRunner(st, nil)
	b64Str := base64.StdEncoding.EncodeToString(testPNGBytes)

	res := r.runJSTask(context.Background(), store.Task{
		ID:       1,
		Name:     "ocr-test",
		TaskType: "js",
		Script: `
			const r1 = await fetch(process.env.OCR_URL, {
				method: "POST",
				body: "data:image/png;base64,` + b64Str + `"
			});
			const t1 = await r1.text();
			const bin = new Uint8Array([137,80,78,71,13,10,26,10,0,0,0,13,73,72,68,82]);
			const r2 = await fetch(process.env.OCR_URL, {
				method: "PUT",
				body: bin
			});
			const t2 = await r2.text();
			if (t1 !== "XYZ9" || t2 !== "XYZ9") {
				return 1;
			}
			return 0;
		`,
	}, store.Profile{ID: 1, Name: "default", TLSProfile: "chrome_133"}, nil, false)

	if !res.Success {
		t.Fatalf("expected JS task to succeed, got: %s", res.Message)
	}
}

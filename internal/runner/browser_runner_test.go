package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/websocket"

	"github.com/sagan/qdgo/internal/store"
)

func TestResolveCDPWebSocketURL(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"webSocketDebuggerUrl": "ws://127.0.0.1:9222/devtools/browser/abc-123",
		})
	}))
	defer srv.Close()

	wsURL, err := resolveCDPWebSocketURL(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("resolveCDPWebSocketURL error: %v", err)
	}
	expectedHost := strings.TrimPrefix(srv.URL, "http://")
	if !strings.HasPrefix(wsURL, "ws://"+expectedHost+"/devtools/browser/abc-123") {
		t.Fatalf("unexpected wsURL: %q (expected host %q)", wsURL, expectedHost)
	}

	direct, err := resolveCDPWebSocketURL(context.Background(), "ws://127.0.0.1:9222/devtools/browser/xyz")
	if err != nil {
		t.Fatalf("direct ws error: %v", err)
	}
	if direct != "ws://127.0.0.1:9222/devtools/browser/xyz" {
		t.Fatalf("unexpected direct wsURL: %q", direct)
	}
}

func TestRealBrowserHTMLAndJSONExecution(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *fhttp.Request) bool { return true },
	}

	type capturedState struct {
		proxyServer   string
		cookies       []map[string]any
		extraHeaders  map[string]string
		userAgent     string
		acceptLang    string
		disposed      bool
		currentMode   string // "html" or "json"
	}
	state := &capturedState{currentMode: "html"}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/test",
			})
			return
		}
		if r.URL.Path != "/devtools/browser/test" {
			fhttp.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}

			sendResult := func(res any) {
				b, _ := json.Marshal(res)
				_ = conn.WriteJSON(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    json.RawMessage(b),
				})
			}
			sendEvent := func(method string, params any) {
				b, _ := json.Marshal(params)
				_ = conn.WriteJSON(map[string]any{
					"method":    method,
					"sessionId": req.SessionID,
					"params":    json.RawMessage(b),
				})
			}

			switch req.Method {
			case "Target.createBrowserContext":
				var p struct {
					ProxyServer string `json:"proxyServer"`
				}
				_ = json.Unmarshal(req.Params, &p)
				state.proxyServer = p.ProxyServer
				sendResult(map[string]string{"browserContextId": "ctx-1"})
			case "Target.disposeBrowserContext":
				state.disposed = true
				sendResult(map[string]any{})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "target-1"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "session-1"})
			case "Network.enable", "Page.enable":
				sendResult(map[string]any{})
			case "Network.setExtraHTTPHeaders":
				var p struct {
					Headers map[string]string `json:"headers"`
				}
				_ = json.Unmarshal(req.Params, &p)
				state.extraHeaders = p.Headers
				sendResult(map[string]any{})
			case "Emulation.setUserAgentOverride":
				var p struct {
					UserAgent      string `json:"userAgent"`
					AcceptLanguage string `json:"acceptLanguage"`
				}
				_ = json.Unmarshal(req.Params, &p)
				state.userAgent = p.UserAgent
				state.acceptLang = p.AcceptLanguage
				sendResult(map[string]any{})
			case "Network.setCookies":
				var p struct {
					Cookies []map[string]any `json:"cookies"`
				}
				_ = json.Unmarshal(req.Params, &p)
				state.cookies = p.Cookies
				sendResult(map[string]any{})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-1", "loaderId": "loader-1"})
				mimeType := "text/html"
				if state.currentMode == "json" {
					mimeType = "application/json"
				}
				sendEvent("Network.responseReceived", map[string]any{
					"requestId": "req-doc-1",
					"frameId":   "frame-1",
					"type":      "Document",
					"response": map[string]any{
						"status":   200,
						"mimeType": mimeType,
						"headers": map[string]string{
							"Content-Type": mimeType,
							"X-Test":       "ok",
						},
					},
				})
				sendEvent("Page.loadEventFired", map[string]any{"timestamp": 1.0})
			case "Runtime.evaluate":
				sendResult(map[string]any{
					"result": map[string]any{
						"type":  "string",
						"value": `<head><title>App</title></head><body><div id="dynamic">Signed in!</div></body>`,
					},
				})
			case "Network.getResponseBody":
				sendResult(map[string]any{
					"body":          `{"ok":true,"mode":"json"}`,
					"base64Encoded": false,
				})
			default:
				sendResult(map[string]any{})
			}
		}
	})
	go func() {
		_ = fhttp.Serve(ln, handler)
	}()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cs := store.CookieSource{Name: "test-cs", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatalf("create cookie source: %v", err)
	}
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         ".example.com",
		Path:           "/",
		Name:           "session",
		Value:          "secret-token",
	}); err != nil {
		t.Fatalf("upsert cookie: %v", err)
	}

	prof := store.Profile{
		Name:                  "browser-prof",
		UserAgent:             "CustomUA/1.0",
		AcceptLanguage:        "zh-CN,zh;q=0.9",
		DefaultCookieSourceID: &cs.ID,
		ProxyURL:              "http://127.0.0.1:8888",
		CustomHeaders:         map[string]string{"X-Profile": "1"},
	}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatalf("create profile: %v", err)
	}

	assertion := store.Assertion{
		Name:         "dynamic-dom",
		StatusCodes:  "200",
		BodyRegex:    `Signed in!`,
		BodyNotRegex: `Login required`,
		HeaderRegex:  `X-Test: ok`,
	}
	if err := st.CreateAssertion(&assertion); err != nil {
		t.Fatalf("create assertion: %v", err)
	}

	task := store.Task{
		Name:        "browser-task",
		TaskType:    "url",
		ProfileID:   prof.ID,
		AssertionID: &assertion.ID,
		URL:         "https://example.com/checkin",
		RealBrowser: true,
		DebugMode:   true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("create task: %v", err)
	}

	r := NewRunner(st, nil)

	// 1. Without browser_cdp_url configured, task should fail with clear message.
	logMissing, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask unexpected error: %v", err)
	}
	if logMissing.Status != "failed" || !strings.Contains(logMissing.Message, "browser_cdp_url") {
		t.Fatalf("expected missing browser_cdp_url failure, got status=%s msg=%q", logMissing.Status, logMissing.Message)
	}

	// 2. Configure browser_cdp_url and run HTML document task.
	if err := st.SaveSettings(store.Settings{
		TelegramNotifyMode: "on_failure",
		BrowserCDPURL:      srvURL,
	}); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	logHTML, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask HTML unexpected error: %v", err)
	}
	if logHTML.Status != "success" {
		t.Fatalf("expected HTML task success, got status=%s msg=%q", logHTML.Status, logHTML.Message)
	}
	if logHTML.CookiesUsed != 1 {
		t.Fatalf("expected 1 cookie used, got %d", logHTML.CookiesUsed)
	}
	if state.proxyServer != "http://127.0.0.1:8888" {
		t.Fatalf("expected proxyServer http://127.0.0.1:8888, got %q", state.proxyServer)
	}
	if state.userAgent != "CustomUA/1.0" || state.acceptLang != "zh-CN,zh;q=0.9" {
		t.Fatalf("unexpected UA/AcceptLang: %q / %q", state.userAgent, state.acceptLang)
	}
	if len(state.cookies) != 1 || state.cookies[0]["name"] != "session" || state.cookies[0]["value"] != "secret-token" {
		t.Fatalf("unexpected injected cookies: %+v", state.cookies)
	}
	if state.extraHeaders["X-Profile"] != "1" {
		t.Fatalf("unexpected extraHeaders: %+v", state.extraHeaders)
	}
	if !state.disposed {
		t.Fatalf("expected browserContext to be disposed")
	}
	if !strings.Contains(logHTML.DebugLog, "[DOM innerHTML]") {
		t.Fatalf("expected debug log to indicate DOM innerHTML, got: %s", logHTML.DebugLog)
	}

	// 3. Test non-HTML (JSON) document path.
	state.currentMode = "json"
	jsonAssertion := store.Assertion{
		Name:        "json-body",
		StatusCodes: "200",
		BodyRegex:   `"mode":"json"`,
	}
	if err := st.CreateAssertion(&jsonAssertion); err != nil {
		t.Fatalf("create json assertion: %v", err)
	}
	task.AssertionID = &jsonAssertion.ID
	if err := st.UpdateTask(&task); err != nil {
		t.Fatalf("update task: %v", err)
	}

	logJSON, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask JSON unexpected error: %v", err)
	}
	if logJSON.Status != "success" {
		t.Fatalf("expected JSON task success, got status=%s msg=%q", logJSON.Status, logJSON.Message)
	}

	// 4. Verify js task cannot enable real_browser.
	jsTask := store.Task{
		Name:        "js-real-browser",
		TaskType:    "js",
		ProfileID:   prof.ID,
		Script:      "console.log('hi')",
		RealBrowser: true,
	}
	if err := st.CreateTask(&jsTask); err == nil {
		t.Fatalf("expected error creating js task with real_browser=true")
	}
}

func TestRealBrowserSPANetworkIdleAndMaxWait(t *testing.T) {
	origQuiet := networkIdleQuietDuration
	origMax := networkIdleMaxWait
	networkIdleQuietDuration = 40 * time.Millisecond
	networkIdleMaxWait = 180 * time.Millisecond
	defer func() {
		networkIdleQuietDuration = origQuiet
		networkIdleMaxWait = origMax
	}()

	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *fhttp.Request) bool { return true },
	}

	var fetchDone atomic.Bool
	var mode atomic.Value
	mode.Store("spa") // "spa" or "hanging"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/spa",
			})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var writeMu sync.Mutex
		writeJSON := func(v any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = conn.WriteJSON(v)
		}

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			sendResult := func(res any) {
				b, _ := json.Marshal(res)
				writeJSON(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    json.RawMessage(b),
				})
			}
			sendEvent := func(method string, params any) {
				b, _ := json.Marshal(params)
				writeJSON(map[string]any{
					"method":    method,
					"sessionId": req.SessionID,
					"params":    json.RawMessage(b),
				})
			}

			switch req.Method {
			case "Target.createBrowserContext":
				sendResult(map[string]string{"browserContextId": "ctx-spa"})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "target-spa"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "session-spa"})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-spa"})
				fetchDone.Store(false)
				sendEvent("Network.responseReceived", map[string]any{
					"requestId": "doc-spa",
					"frameId":   "frame-spa",
					"type":      "Document",
					"response": map[string]any{
						"status":   200,
						"mimeType": "text/html",
						"headers":  map[string]string{"Content-Type": "text/html"},
					},
				})
				sendEvent("Page.loadEventFired", map[string]any{"timestamp": 1.0})

				// Simulate an SPA fetch() started right after loadEventFired.
				curMode := mode.Load().(string)
				go func() {
					time.Sleep(15 * time.Millisecond)
					sendEvent("Network.requestWillBeSent", map[string]any{
						"requestId": "fetch-1",
						"type":      "Fetch",
					})
					if curMode == "spa" {
						time.Sleep(60 * time.Millisecond)
						fetchDone.Store(true)
						sendEvent("Network.loadingFinished", map[string]any{
							"requestId": "fetch-1",
						})
					}
					// In "hanging" mode, fetch-1 never finishes, so networkIdleMaxWait must cap it.
				}()
			case "Runtime.evaluate":
				html := `<body>Loading...</body>`
				if fetchDone.Load() || mode.Load().(string) == "hanging" {
					html = `<body><div>SPA JSON Loaded</div></body>`
				}
				sendResult(map[string]any{
					"result": map[string]any{"type": "string", "value": html},
				})
			default:
				sendResult(map[string]any{})
			}
		}
	})
	go func() {
		_ = fhttp.Serve(ln, handler)
	}()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	_ = st.SaveSettings(store.Settings{
		TelegramNotifyMode: "on_failure",
		BrowserCDPURL:      srvURL,
	})
	prof := store.Profile{Name: "spa-prof"}
	_ = st.CreateProfile(&prof)
	assertion := store.Assertion{
		Name:        "spa-content",
		StatusCodes: "200",
		BodyRegex:   `SPA JSON Loaded`,
	}
	_ = st.CreateAssertion(&assertion)
	task := store.Task{
		Name:           "spa-task",
		TaskType:       "url",
		ProfileID:      prof.ID,
		AssertionID:    &assertion.ID,
		URL:            "https://spa.example.com",
		TimeoutSeconds: 5,
		RealBrowser:    true,
	}
	_ = st.CreateTask(&task)

	r := NewRunner(st, nil)

	// 1. SPA fetch finishes after loadEventFired -> network idle waits and captures rendered DOM.
	logSPA, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask SPA error: %v", err)
	}
	if logSPA.Status != "success" {
		t.Fatalf("expected SPA task success, got %s (%s)", logSPA.Status, logSPA.Message)
	}

	// 2. Hanging fetch -> hits hardcoded networkIdleMaxWait (180ms in test) and finishes without hanging.
	mode.Store("hanging")
	start := time.Now()
	logHang, err := r.RunTask(context.Background(), task.ID, "manual")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunTask hanging error: %v", err)
	}
	if logHang.Status != "success" {
		t.Fatalf("expected hanging task to finish via max wait, got %s (%s)", logHang.Status, logHang.Message)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected max wait cap to bound execution, took %v", elapsed)
	}
}

func TestParseProxyForCDP(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantSrv  string
		wantUser string
		wantPass string
		wantErr  bool
	}{
		{name: "empty", raw: "   ", wantSrv: ""},
		{name: "http", raw: "http://127.0.0.1:7890", wantSrv: "http://127.0.0.1:7890"},
		{name: "socks5", raw: "socks5://127.0.0.1:1080", wantSrv: "socks5://127.0.0.1:1080"},
		{name: "socks5h", raw: "socks5h://127.0.0.1:1080", wantSrv: "socks5://127.0.0.1:1080"},
		{name: "socks5h with auth and uppercase", raw: "SOCKS5H://alice:s3cr3t@127.0.0.1:1080", wantSrv: "socks5://127.0.0.1:1080", wantUser: "alice", wantPass: "s3cr3t"},
		{name: "socks5h ipv6", raw: "socks5h://[::1]:1080", wantSrv: "socks5://[::1]:1080"},
		{name: "invalid", raw: "://bad", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, user, pass, err := parseProxyForCDP(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if srv != tc.wantSrv || user != tc.wantUser || pass != tc.wantPass {
				t.Fatalf("parseProxyForCDP(%q) = (%q, %q, %q), want (%q, %q, %q)", tc.raw, srv, user, pass, tc.wantSrv, tc.wantUser, tc.wantPass)
			}
		})
	}
}

func TestTestBrowserCDP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()
	wsBase := "ws://" + ln.Addr().String()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *fhttp.Request) bool { return true }}
	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": wsBase + "/devtools/browser/test-cdp",
			})
			return
		}
		if r.URL.Path != "/devtools/browser/test-cdp" {
			fhttp.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			if req.Method == "Browser.getVersion" {
				_ = conn.WriteJSON(map[string]any{
					"id": req.ID,
					"result": map[string]string{
						"protocolVersion": "1.3",
						"product":         "Chrome/125.0.0.0",
						"userAgent":       "Mozilla/5.0 Test",
					},
				})
			}
		}
	})
	go func() {
		_ = fhttp.Serve(ln, handler)
	}()

	info, err := TestBrowserCDP(context.Background(), srvURL)
	if err != nil {
		t.Fatalf("TestBrowserCDP HTTP error: %v", err)
	}
	if info.Product != "Chrome/125.0.0.0" || info.ProtocolVersion != "1.3" {
		t.Fatalf("unexpected CDP version info: %+v", info)
	}

	wsInfo, err := TestBrowserCDP(context.Background(), wsBase+"/devtools/browser/test-cdp")
	if err != nil {
		t.Fatalf("TestBrowserCDP WS error: %v", err)
	}
	if wsInfo.Product != "Chrome/125.0.0.0" {
		t.Fatalf("unexpected CDP WS version info: %+v", wsInfo)
	}

	if _, err := TestBrowserCDP(context.Background(), ""); err == nil {
		t.Fatalf("expected error for empty CDP URL")
	}
}

func TestRealBrowserDebugScreenshotLifecycle(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *fhttp.Request) bool { return true },
	}
	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x01, 0x02, 0x03}
	fakePNGB64 := base64.StdEncoding.EncodeToString(fakePNG)
	var screenshotCalls atomic.Int32
	var failPageLoad atomic.Bool

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/shot-test",
			})
			return
		}
		if r.URL.Path != "/devtools/browser/shot-test" {
			fhttp.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var writeMu sync.Mutex
		writeJSON := func(v any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = conn.WriteJSON(v)
		}

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			sendResult := func(res any) {
				b, _ := json.Marshal(res)
				writeJSON(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    json.RawMessage(b),
				})
			}
			sendEvent := func(method string, params any) {
				b, _ := json.Marshal(params)
				writeJSON(map[string]any{
					"method":    method,
					"sessionId": req.SessionID,
					"params":    json.RawMessage(b),
				})
			}

			switch req.Method {
			case "Target.createBrowserContext":
				sendResult(map[string]string{"browserContextId": "ctx-1"})
			case "Target.disposeBrowserContext":
				sendResult(map[string]any{})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "target-1"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "session-1"})
			case "Network.enable", "Page.enable":
				sendResult(map[string]any{})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-1", "loaderId": "loader-1"})
				go func() {
					if failPageLoad.Load() {
						sendEvent("Network.loadingFailed", map[string]any{
							"requestId": "doc-1",
							"type":      "Document",
							"errorText": "net::ERR_CONNECTION_REFUSED",
						})
						return
					}
					sendEvent("Network.responseReceived", map[string]any{
						"requestId": "doc-1",
						"frameId":   "frame-1",
						"type":      "Document",
						"response": map[string]any{
							"status":   200,
							"mimeType": "text/html",
							"headers":  map[string]any{"Content-Type": "text/html"},
						},
					})
					sendEvent("Network.loadingFinished", map[string]any{"requestId": "doc-1"})
					sendEvent("Page.loadEventFired", map[string]any{"timestamp": 1.0})
				}()
			case "Runtime.evaluate":
				sendResult(map[string]any{
					"result": map[string]any{"value": "<html><body>ok</body></html>"},
				})
			case "Page.captureScreenshot":
				screenshotCalls.Add(1)
				sendResult(map[string]string{"data": fakePNGB64})
			default:
				sendResult(map[string]any{})
			}
		}
	})
	go func() {
		_ = fhttp.Serve(ln, handler)
	}()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	cfg.BrowserCDPURL = srvURL
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	p := &store.Profile{Name: "p-shot", TLSProfile: "chrome_120"}
	if err := st.CreateProfile(p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	task := &store.Task{
		Name:           "shot-task",
		ProfileID:      p.ID,
		TaskType:       "url",
		URL:            "https://example.com/",
		Method:         "GET",
		TimeoutSeconds: 10,
		RealBrowser:    true,
		DebugMode:      false,
		Enabled:        true,
	}
	if err := st.CreateTask(task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	dataDir := t.TempDir()
	r := NewRunner(st, nil)
	r.SetDataDir(dataDir)

	// 1. Manual Run Debug when task.DebugMode is false -> captures screenshot.
	log1, err := r.RunTaskWithDebug(context.Background(), task.ID, "manual", true)
	if err != nil {
		t.Fatalf("RunTaskWithDebug #1 err: %v", err)
	}
	if !log1.HasScreenshot || log1.Screenshot == "" {
		t.Fatalf("expected screenshot on log1, got %+v", log1)
	}
	shot1Path := filepath.Join(dataDir, "screenshots", log1.Screenshot)
	gotBytes, err := os.ReadFile(shot1Path)
	if err != nil {
		t.Fatalf("read shot1: %v", err)
	}
	if string(gotBytes) != string(fakePNG) {
		t.Fatalf("unexpected screenshot bytes: %v", gotBytes)
	}

	// 2. Task fails during page load in debug mode -> still captures screenshot, and deletes shot1.
	failPageLoad.Store(true)
	log2, err := r.RunTaskWithDebug(context.Background(), task.ID, "manual", true)
	if err != nil {
		t.Fatalf("RunTaskWithDebug #2 err: %v", err)
	}
	if log2.Status != "failed" {
		t.Fatalf("expected failed status on log2, got %s", log2.Status)
	}
	if !log2.HasScreenshot || log2.Screenshot == "" {
		t.Fatalf("expected screenshot on failed debug log2, got %+v", log2)
	}
	if _, err := os.Stat(shot1Path); !os.IsNotExist(err) {
		t.Fatalf("expected old screenshot %s to be deleted, stat err=%v", shot1Path, err)
	}
	oldLog1, err := st.GetTaskLog(log1.ID)
	if err != nil {
		t.Fatalf("GetTaskLog(log1): %v", err)
	}
	if oldLog1.HasScreenshot || oldLog1.Screenshot != "" {
		t.Fatalf("expected log1 screenshot cleared in DB, got %+v", oldLog1)
	}
	shot2Path := filepath.Join(dataDir, "screenshots", log2.Screenshot)
	if _, err := os.Stat(shot2Path); err != nil {
		t.Fatalf("expected shot2 to exist: %v", err)
	}

	// 3. Task has debug_mode=true in properties -> normal RunTask captures screenshot and deletes shot2.
	failPageLoad.Store(false)
	task.DebugMode = true
	if err := st.UpdateTask(task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	log3, err := r.RunTask(context.Background(), task.ID, "cron")
	if err != nil {
		t.Fatalf("RunTask #3 err: %v", err)
	}
	if !log3.HasScreenshot || log3.Screenshot == "" {
		t.Fatalf("expected screenshot on log3 with task.DebugMode=true, got %+v", log3)
	}
	if _, err := os.Stat(shot2Path); !os.IsNotExist(err) {
		t.Fatalf("expected shot2 to be deleted, stat err=%v", err)
	}
	shot3Path := filepath.Join(dataDir, "screenshots", log3.Screenshot)

	// 4. Re-run with debug disabled -> no new screenshot, and shot3 is deleted.
	task.DebugMode = false
	if err := st.UpdateTask(task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	log4, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask #4 err: %v", err)
	}
	if log4.HasScreenshot || log4.Screenshot != "" {
		t.Fatalf("expected no screenshot on non-debug log4, got %+v", log4)
	}
	if _, err := os.Stat(shot3Path); !os.IsNotExist(err) {
		t.Fatalf("expected shot3 to be deleted on non-debug re-run, stat err=%v", err)
	}
	if screenshotCalls.Load() != 3 {
		t.Fatalf("expected 3 CDP Page.captureScreenshot calls, got %d", screenshotCalls.Load())
	}
}

func TestRealBrowserLocalStorageInjection(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *fhttp.Request) bool { return true },
	}
	var injectedScript atomic.Value

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/test-ls",
			})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			sendResult := func(res any) {
				b, _ := json.Marshal(res)
				_ = conn.WriteJSON(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    json.RawMessage(b),
				})
			}
			sendEvent := func(method string, params any) {
				b, _ := json.Marshal(params)
				_ = conn.WriteJSON(map[string]any{
					"method":    method,
					"sessionId": req.SessionID,
					"params":    json.RawMessage(b),
				})
			}
			switch req.Method {
			case "Target.createBrowserContext":
				sendResult(map[string]string{"browserContextId": "ctx-1"})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "target-1"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "session-1"})
			case "Page.addScriptToEvaluateOnNewDocument":
				var p struct {
					Source string `json:"source"`
				}
				_ = json.Unmarshal(req.Params, &p)
				injectedScript.Store(p.Source)
				sendResult(map[string]any{"identifier": "1"})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-1", "loaderId": "loader-1"})
				sendEvent("Network.responseReceived", map[string]any{
					"requestId": "req-doc-1",
					"frameId":   "frame-1",
					"type":      "Document",
					"response": map[string]any{
						"status":   200,
						"mimeType": "text/html",
						"headers":  map[string]string{"Content-Type": "text/html"},
					},
				})
				sendEvent("Network.loadingFinished", map[string]any{"requestId": "req-doc-1"})
				sendEvent("Page.loadEventFired", map[string]any{})
			case "Runtime.evaluate":
				sendResult(map[string]any{"result": map[string]any{"value": "<html>ok</html>"}})
			default:
				sendResult(map[string]any{})
			}
		}
	})
	srv := &fhttp.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.BrowserCDPURL = srvURL
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	prof := store.Profile{Name: "p-rb-ls", TLSProfile: "chrome_146"}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}
	task := store.Task{
		Name:        "rb-ls",
		TaskType:    "url",
		ProfileID:   prof.ID,
		URL:         "https://app.example.com/checkin",
		RealBrowser: true,
		Env:         `LOCAL_STORAGE={"app.example.com":{"updated_at":1234,"data":{"auth":"xyz"}}}`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected success, got %+v", logEntry)
	}
	gotScript, _ := injectedScript.Load().(string)
	if !strings.Contains(gotScript, "app.example.com") || !strings.Contains(gotScript, "xyz") {
		t.Fatalf("expected real_browser to inject localStorage script before navigation, got: %q", gotScript)
	}
}

func TestRealBrowserURLScriptExecution(t *testing.T) {
	origQuiet := networkIdleQuietDuration
	origMax := networkIdleMaxWait
	networkIdleQuietDuration = 20 * time.Millisecond
	networkIdleMaxWait = 200 * time.Millisecond
	defer func() {
		networkIdleQuietDuration = origQuiet
		networkIdleMaxWait = origMax
	}()

	type evalRecord struct {
		Expression    string `json:"expression"`
		AwaitPromise  bool   `json:"awaitPromise"`
		ReturnByValue bool   `json:"returnByValue"`
	}

	var mu sync.Mutex
	var evalMode string // "obj_ok" | "nonzero" | "other_ok" | "exception"
	var evalCalls []evalRecord

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"Browser":              "Chrome/146.0.0.0",
				"webSocketDebuggerUrl": "ws://" + ln.Addr().String() + "/devtools/browser/test",
			})
			return
		}
		if r.URL.Path != "/devtools/browser/test" {
			fhttp.NotFound(w, r)
			return
		}
		upgrader := websocket.Upgrader{CheckOrigin: func(*fhttp.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var writeMu sync.Mutex
		sendJSON := func(v any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = conn.WriteJSON(v)
		}

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			sendResult := func(res any) {
				sendJSON(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": res})
			}
			sendEvent := func(method string, params any) {
				sendJSON(map[string]any{"method": method, "sessionId": req.SessionID, "params": params})
			}

			switch req.Method {
			case "Target.createBrowserContext":
				sendResult(map[string]string{"browserContextId": "bc-script"})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "tgt-script"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "sid-script"})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-1", "loaderId": "loader-1"})
				sendEvent("Network.responseReceived", map[string]any{
					"requestId": "req-doc-1",
					"frameId":   "frame-1",
					"type":      "Document",
					"response": map[string]any{
						"status":   200,
						"mimeType": "text/html",
						"headers":  map[string]string{"Content-Type": "text/html"},
					},
				})
				sendEvent("Page.loadEventFired", map[string]any{"timestamp": 1.0})
			case "Network.getAllCookies":
				sendResult(map[string]any{
					"cookies": []map[string]any{
						{
							"name":     "sid",
							"value":    "fresh-cookie",
							"domain":   "app.example.com",
							"path":     "/",
							"secure":   true,
							"httpOnly": true,
							"session":  true,
						},
					},
				})
			case "Page.createIsolatedWorld":
				sendResult(map[string]any{"executionContextId": 42})
			case "Runtime.evaluate":
				var p evalRecord
				_ = json.Unmarshal(req.Params, &p)
				if strings.Contains(p.Expression, "document.documentElement") {
					sendResult(map[string]any{"result": map[string]any{"type": "string", "value": "<html><body>CheckedInOK</body></html>"}})
					continue
				}
				if strings.Contains(p.Expression, "__qdgo_next_request") || strings.Contains(p.Expression, "__qdgo_cdp_resolve") || strings.HasPrefix(p.Expression, "globalThis.process = globalThis.process || {}") {
					if p.Expression == "globalThis.__qdgo_next_request()" {
						// Hold open until connection closes or context cancels; do not reply immediately.
						continue
					}
					sendResult(map[string]any{"result": map[string]any{"type": "undefined"}})
					continue
				}
				mu.Lock()
				evalCalls = append(evalCalls, p)
				mode := evalMode
				mu.Unlock()
				switch mode {
				case "obj_ok":
					sendResult(map[string]any{
						"result": map[string]any{
							"type": "object",
							"value": map[string]any{
								"exit_status":    0,
								"update_env":     map[string]string{"TOKEN": "tok-123"},
								"update_cookies": true,
								"points":         42,
							},
						},
					})
				case "nonzero":
					sendResult(map[string]any{
						"result": map[string]any{
							"type":  "number",
							"value": 2,
						},
					})
				case "other_ok":
					sendResult(map[string]any{
						"result": map[string]any{
							"type":  "object",
							"value": map[string]any{"msg": "done"},
						},
					})
				case "exception":
					sendResult(map[string]any{
						"result": map[string]any{"type": "object"},
						"exceptionDetails": map[string]any{
							"text": "Uncaught (in promise)",
							"exception": map[string]any{
								"type":        "object",
								"subtype":     "error",
								"description": "Error: boom from page script",
							},
						},
					})
				}
			default:
				sendResult(map[string]any{})
			}
		}
	})
	srv := &fhttp.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.BrowserCDPURL = srvURL
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	prof := store.Profile{Name: "p-rb-script", TLSProfile: "chrome_146"}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}
	assertion := store.Assertion{
		Name:        "Check DOM",
		StatusCodes: "200",
		BodyRegex:   "CheckedInOK",
	}
	if err := st.CreateAssertion(&assertion); err != nil {
		t.Fatal(err)
	}

	urlTpl := store.Template{
		Name:   "Browser Checkin Tpl",
		Type:   "url",
		Script: `(async () => ({ exit_status: 0, update_env: { TOKEN: "tok-123" }, update_cookies: true, points: 42 }))()`,
	}
	if err := st.CreateTemplate(&urlTpl); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:        "rb-script-task",
		TaskType:    "url",
		TemplateID:  &urlTpl.ID,
		ProfileID:   prof.ID,
		AssertionID: &assertion.ID,
		URL:         "https://app.example.com/checkin",
		DebugMode:   true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if !task.RealBrowser {
		t.Fatalf("expected RealBrowser=true from url template")
	}

	r := NewRunner(st, nil)

	// 1. Object return with exit_status: 0, update_env, update_cookies + assertion pass
	mu.Lock()
	evalMode = "obj_ok"
	evalCalls = nil
	mu.Unlock()
	log1, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask obj_ok: %v", err)
	}
	if log1.Status != "success" {
		t.Fatalf("expected success, got %+v", log1)
	}
	if !strings.Contains(log1.ResponseSnippet, `"points":42`) || !strings.Contains(log1.DebugLog, "=== SCRIPT RESULT ===") {
		t.Fatalf("expected script JSON in response_snippet and debug_log, got snippet=%q debug=%q", log1.ResponseSnippet, log1.DebugLog)
	}
	mu.Lock()
	if len(evalCalls) != 1 || !evalCalls[0].AwaitPromise || !evalCalls[0].ReturnByValue || evalCalls[0].Expression != urlTpl.Script {
		t.Fatalf("unexpected Runtime.evaluate call: %+v", evalCalls)
	}
	mu.Unlock()
	updatedTask, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updatedTask.Env, "TOKEN=tok-123") {
		t.Fatalf("expected TOKEN=tok-123 in task env, got %q", updatedTask.Env)
	}
	if !updatedTask.HasCachedCookie {
		t.Fatalf("expected task cached cookies to be saved via update_cookies")
	}

	// 2. Non-zero numeric return -> task fails
	mu.Lock()
	evalMode = "nonzero"
	mu.Unlock()
	log2, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask nonzero: %v", err)
	}
	if log2.Status != "failed" || !strings.Contains(log2.Message, "non-zero") {
		t.Fatalf("expected failed with non-zero message, got %+v", log2)
	}

	// 3. Other return value -> succeeds if assertion passes
	mu.Lock()
	evalMode = "other_ok"
	mu.Unlock()
	log3, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask other_ok: %v", err)
	}
	if log3.Status != "success" {
		t.Fatalf("expected success for other return value, got %+v", log3)
	}

	// 4. Assertion still checked after script succeeds
	badAssertion := store.Assertion{
		Name:        "Missing Marker",
		StatusCodes: "200",
		BodyRegex:   "NEVER_MATCHES",
	}
	if err := st.CreateAssertion(&badAssertion); err != nil {
		t.Fatal(err)
	}
	updatedTask.AssertionID = &badAssertion.ID
	if err := st.UpdateTask(&updatedTask); err != nil {
		t.Fatal(err)
	}
	log4, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask bad assertion: %v", err)
	}
	if log4.Status != "failed" {
		t.Fatalf("expected failed when assertion fails after script, got %+v", log4)
	}

	// 5. Script throws / rejects -> task fails
	mu.Lock()
	evalMode = "exception"
	mu.Unlock()
	log5, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask exception: %v", err)
	}
	if log5.Status != "failed" || !strings.Contains(log5.Message, "boom from page script") {
		t.Fatalf("expected failed with script exception message, got %+v", log5)
	}
}

func TestRealBrowserIsolatedWorldAndBindings(t *testing.T) {
	origQuiet := networkIdleQuietDuration
	origMax := networkIdleMaxWait
	networkIdleQuietDuration = 20 * time.Millisecond
	networkIdleMaxWait = 200 * time.Millisecond
	defer func() {
		networkIdleQuietDuration = origQuiet
		networkIdleMaxWait = origMax
	}()

	var mu sync.Mutex
	var createdWorldName string
	var createdWorldFrame string
	var runtimeEnableCalled bool
	var runtimeAddBindingCalled bool
	var userScriptContextID int64
	var dispatchedMouse map[string]any
	var mainWorldEvalExpr string
	var resolvedCalls []string
	var nextReqCount int
	var injectedProcessEnvExpr string

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srvURL := "http://" + ln.Addr().String()

	handler := fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		if r.URL.Path == "/json/version" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"Browser":              "Chrome/146.0.0.0",
				"webSocketDebuggerUrl": "ws://" + ln.Addr().String() + "/devtools/browser/test",
			})
			return
		}
		if r.URL.Path != "/devtools/browser/test" {
			fhttp.NotFound(w, r)
			return
		}
		upgrader := websocket.Upgrader{CheckOrigin: func(*fhttp.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var writeMu sync.Mutex
		sendJSON := func(v any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = conn.WriteJSON(v)
		}

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
				SessionID string          `json:"sessionId"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			sendResult := func(res any) {
				sendJSON(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": res})
			}
			sendEvent := func(method string, params any) {
				sendJSON(map[string]any{"method": method, "sessionId": req.SessionID, "params": params})
			}

			switch req.Method {
			case "Target.createBrowserContext":
				sendResult(map[string]string{"browserContextId": "bc-iso"})
			case "Target.createTarget":
				sendResult(map[string]string{"targetId": "tgt-iso"})
			case "Target.attachToTarget":
				sendResult(map[string]string{"sessionId": "sid-iso"})
			case "Page.navigate":
				sendResult(map[string]string{"frameId": "frame-iso-1", "loaderId": "loader-1"})
				sendEvent("Network.responseReceived", map[string]any{
					"requestId": "req-doc-1",
					"frameId":   "frame-iso-1",
					"type":      "Document",
					"response": map[string]any{
						"status":   200,
						"mimeType": "text/html",
						"headers":  map[string]string{"Content-Type": "text/html"},
					},
				})
				sendEvent("Page.loadEventFired", map[string]any{"timestamp": 1.0})
			case "Page.createIsolatedWorld":
				var p struct {
					FrameID   string `json:"frameId"`
					WorldName string `json:"worldName"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				createdWorldFrame = p.FrameID
				createdWorldName = p.WorldName
				mu.Unlock()
				sendResult(map[string]any{"executionContextId": 99})
			case "Runtime.enable":
				mu.Lock()
				runtimeEnableCalled = true
				mu.Unlock()
				sendResult(map[string]any{})
			case "Runtime.addBinding":
				mu.Lock()
				runtimeAddBindingCalled = true
				mu.Unlock()
				sendResult(map[string]any{})
			case "Input.dispatchMouseEvent":
				var p map[string]any
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				dispatchedMouse = p
				mu.Unlock()
				sendResult(map[string]any{})
			case "Runtime.evaluate":
				var p struct {
					ContextID     int64  `json:"contextId"`
					Expression    string `json:"expression"`
					AwaitPromise  bool   `json:"awaitPromise"`
					ReturnByValue bool   `json:"returnByValue"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if strings.Contains(p.Expression, "document.documentElement") {
					sendResult(map[string]any{"result": map[string]any{"type": "string", "value": "<html><body>OK</body></html>"}})
					continue
				}
				if p.Expression == "globalThis.__qdgo_next_request()" {
					mu.Lock()
					nextReqCount++
					n := nextReqCount
					mu.Unlock()
					switch n {
					case 1:
						sendResult(map[string]any{"result": map[string]any{"type": "string", "value": `{"id":1,"kind":"cdp","method":"Input.dispatchMouseEvent","params":{"type":"mousePressed","x":10,"y":20,"button":"left"}}`}})
					case 2:
						sendResult(map[string]any{"result": map[string]any{"type": "string", "value": `{"id":2,"kind":"eval","expression":"window.__APP_STATE__.token"}`}})
					default:
						// Hang on 3rd pull until cancelled when user script finishes.
					}
					continue
				}
				if strings.Contains(p.Expression, "__qdgo_next_request") {
					sendResult(map[string]any{"result": map[string]any{"type": "undefined"}})
					continue
				}
				if strings.HasPrefix(p.Expression, "globalThis.process = globalThis.process || {}") {
					mu.Lock()
					injectedProcessEnvExpr = p.Expression
					mu.Unlock()
					sendResult(map[string]any{"result": map[string]any{"type": "undefined"}})
					continue
				}
				if strings.HasPrefix(p.Expression, "globalThis.__qdgo_cdp_resolve(") {
					mu.Lock()
					resolvedCalls = append(resolvedCalls, p.Expression)
					mu.Unlock()
					sendResult(map[string]any{"result": map[string]any{"type": "undefined"}})
					continue
				}
				if p.ContextID == 0 {
					// Main world eval from cdpEval()
					mu.Lock()
					mainWorldEvalExpr = p.Expression
					mu.Unlock()
					sendResult(map[string]any{"result": map[string]any{"type": "string", "value": "secret-token"}})
					continue
				}
				// User script in isolated world
				mu.Lock()
				userScriptContextID = p.ContextID
				mu.Unlock()
				go func(reqID int64, sid string) {
					for i := 0; i < 50; i++ {
						mu.Lock()
						done := len(resolvedCalls) >= 2
						mu.Unlock()
						if done {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
					sendJSON(map[string]any{
						"id":        reqID,
						"sessionId": sid,
						"result": map[string]any{
							"result": map[string]any{
								"type":  "object",
								"value": map[string]any{"ok": true},
							},
						},
					})
				}(req.ID, req.SessionID)
			default:
				sendResult(map[string]any{})
			}
		}
	})
	srv := &fhttp.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg, _ := st.GetSettings()
	cfg.BrowserCDPURL = srvURL
	_ = st.SaveSettings(cfg)

	env := store.Env{
		Name: "iso-env",
		Vars: map[string]string{
			"SHARED":   "from-profile",
			"OVERRIDE": "from-profile",
		},
	}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatal(err)
	}
	prof := store.Profile{Name: "p-iso", TLSProfile: "chrome_146", EnvID: &env.ID}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}
	task := store.Task{
		Name:        "rb-iso-task",
		TaskType:    "url",
		ProfileID:   prof.ID,
		URL:         "https://app.example.com/",
		Env:         "OVERRIDE=from-task\nTASK_ONLY=yes",
		RealBrowser: true,
		Script:      `(async () => { await Input.dispatchMouseEvent({ type: "mousePressed", x: 10, y: 20, button: "left" }); const tok = await cdpEval("window.__APP_STATE__.token"); return { ok: true, tok }; })()`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected success, got %+v", logEntry)
	}

	mu.Lock()
	defer mu.Unlock()
	if runtimeEnableCalled {
		t.Fatalf("expected Runtime.enable NOT to be called")
	}
	if runtimeAddBindingCalled {
		t.Fatalf("expected Runtime.addBinding NOT to be called")
	}
	if createdWorldFrame != "frame-iso-1" || createdWorldName != isolatedWorldName {
		t.Fatalf("unexpected isolated world creation: frame=%q name=%q", createdWorldFrame, createdWorldName)
	}
	if userScriptContextID != 99 {
		t.Fatalf("expected user script to run in contextId=99, got %d", userScriptContextID)
	}
	if dispatchedMouse["type"] != "mousePressed" || dispatchedMouse["button"] != "left" {
		t.Fatalf("expected Input.dispatchMouseEvent to be forwarded, got %+v", dispatchedMouse)
	}
	if mainWorldEvalExpr != "window.__APP_STATE__.token" {
		t.Fatalf("expected cdpEval to run in main world, got %q", mainWorldEvalExpr)
	}
	if len(resolvedCalls) != 2 {
		t.Fatalf("expected 2 resolved binding callbacks, got %d: %v", len(resolvedCalls), resolvedCalls)
	}
	if !strings.Contains(injectedProcessEnvExpr, `"SHARED":"from-profile"`) ||
		!strings.Contains(injectedProcessEnvExpr, `"OVERRIDE":"from-task"`) ||
		!strings.Contains(injectedProcessEnvExpr, `"TASK_ONLY":"yes"`) ||
		!strings.Contains(injectedProcessEnvExpr, `"URL":"https://app.example.com/"`) {
		t.Fatalf("unexpected injected process.env expression: %q", injectedProcessEnvExpr)
	}
}

func TestCompactUnescapedJSON(t *testing.T) {
	raw := json.RawMessage(`{"log": "\n                \u4eca\u65e5\u7b7e\u5230\u83b7\u5f97\u9e21\u817f5\u4e2a\uff0c\u5f53\u524d\u6392\u540d\u7b2c7186\n              ", "n": 1000000, "html": "<a&b>"}`)
	got := compactUnescapedJSON(raw)
	want := `{"html":"<a&b>","log":"\n                今日签到获得鸡腿5个，当前排名第7186\n              ","n":1000000}`
	if got != want {
		t.Fatalf("compactUnescapedJSON mismatch:\n got: %s\nwant: %s", got, want)
	}
}

func TestRunRealBrowserTaskInjectsBaseDomainCookiesIgnoringPath(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{Name: "spa-cs", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []*store.CookieStoreEntry{
		{
			CookieSourceID: cs.ID,
			Domain:         ".example.com",
			Path:           "/api/v1",
			Name:           "api_session",
			Value:          "subpath-tok",
			Secure:         true,
		},
		{
			CookieSourceID: cs.ID,
			Domain:         "api.example.com",
			Path:           "/api/v1",
			Name:           "api_hostonly",
			Value:          "hostonly-tok",
			HostOnly:       true,
			Secure:         true,
		},
		{
			CookieSourceID: cs.ID,
			Domain:         ".other.com",
			Path:           "/",
			Name:           "other_session",
			Value:          "should-not-inject",
		},
	} {
		if err := st.UpsertCookieStoreEntry(entry); err != nil {
			t.Fatal(err)
		}
	}

	prof := store.Profile{
		Name:                  "browser-prof",
		TLSProfile:            "chrome_146",
		DefaultCookieSourceID: &cs.ID,
	}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:        "spa-checkin",
		TaskType:    "url",
		ProfileID:   prof.ID,
		URL:         "https://www.example.com/",
		RealBrowser: true,
		Enabled:     true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	cookieRes, err := r.resolveCookies(context.Background(), task, task.URL, prof)
	if err != nil {
		t.Fatalf("resolveCookies: %v", err)
	}
	if cookieRes.Count != 2 {
		t.Fatalf("expected 2 base-domain cookies, got %d (%+v)", cookieRes.Count, cookieRes.Matched)
	}

	cdpCookies := buildCDPCookies(cookieRes.Matched, task.URL, cookieRes.FromCache)
	if len(cdpCookies) != 2 {
		t.Fatalf("expected 2 CDP cookies, got %d (%+v)", len(cdpCookies), cdpCookies)
	}
	byName := make(map[string]map[string]any, len(cdpCookies))
	for _, c := range cdpCookies {
		name, _ := c["name"].(string)
		byName[name] = c
	}
	if byName["api_session"]["domain"] != ".example.com" || byName["api_session"]["path"] != "/api/v1" {
		t.Fatalf("unexpected api_session CDP cookie: %+v", byName["api_session"])
	}
	if byName["api_hostonly"]["url"] != "https://api.example.com/api/v1" {
		t.Fatalf("unexpected api_hostonly CDP cookie (expected hostOnly url on api.example.com): %+v", byName["api_hostonly"])
	}
	if _, exists := byName["other_session"]; exists {
		t.Fatalf("did not expect other_session to be injected")
	}
}

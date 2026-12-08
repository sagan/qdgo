package runner

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	"github.com/bogdanfinn/websocket"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

func TestVirtualCDPProxy(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{Name: "cs", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         ".example.com",
		Path:           "/",
		Name:           "sid",
		Value:          "secret-cookie",
	}); err != nil {
		t.Fatal(err)
	}

	prof := store.Profile{
		Name:           "p1",
		TLSProfile:     "chrome_146",
		UserAgent:      "CustomUA/1.0",
		AcceptLanguage: "zh-CN,zh;q=0.9",
		ProxyURL:              "http://user:pass@127.0.0.1:8888",
		DefaultCookieSourceID: &cs.ID,
		CustomHeaders:         map[string]string{"X-Custom": "hello"},
	}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:      "t1",
		TaskType:  "js",
		ProfileID: prof.ID,
		URL:       "https://example.com",
	}

	var (
		mu       sync.Mutex
		recorded []cdpRequest
	)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *fhttp.Request) bool { return true }}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstreamBaseURL := "http://" + ln.Addr().String()
	upstreamWSURL := "ws://" + ln.Addr().String() + "/devtools/browser/upstream-1"

	upstreamMux := fhttp.NewServeMux()
	upstreamMux.HandleFunc("/json/version", func(w fhttp.ResponseWriter, r *fhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Browser":              "Chrome/146.0",
			"webSocketDebuggerUrl": upstreamWSURL,
		})
	})
	upstreamMux.HandleFunc("/devtools/browser/upstream-1", func(w fhttp.ResponseWriter, r *fhttp.Request) {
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
			var req cdpRequest
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			mu.Lock()
			recorded = append(recorded, req)
			mu.Unlock()

			switch req.Method {
			case "Target.createBrowserContext":
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"browserContextId": "ctx-iso-1"},
				})
			case "Target.createTarget":
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"targetId": "tgt-1"},
				})
			case "Target.setAutoAttach":
				// Emit one unrelated target (should be filtered) and one isolated target (should be configured & forwarded)
				_ = conn.WriteJSON(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{
						"sessionId": "sess-other",
						"targetInfo": map[string]any{
							"targetId":         "tgt-other",
							"type":             "page",
							"browserContextId": "ctx-default",
						},
					},
				})
				_ = conn.WriteJSON(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{
						"sessionId": "sess-iso-1",
						"targetInfo": map[string]any{
							"targetId":         "tgt-1",
							"type":             "page",
							"browserContextId": "ctx-iso-1",
						},
					},
				})
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{},
				})
			default:
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{},
				})
			}
		}
	})
	upstreamSrv := &fhttp.Server{Handler: upstreamMux}
	go func() { _ = upstreamSrv.Serve(ln) }()
	defer upstreamSrv.Close()

	r := NewRunner(st, nil)
	jar, _ := cookiejar.New(nil)
	cm := newCookieMatcher(r, task, prof, jar)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proxy, err := startVirtualCDPProxy(ctx, upstreamBaseURL, prof, cm, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	// 1. Verify /json/version rewrites webSocketDebuggerUrl to proxy
	verResp, err := http.Get(proxy.BaseURL() + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	defer verResp.Body.Close()
	var verInfo struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(verResp.Body).Decode(&verInfo); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(verInfo.WebSocketDebuggerURL, "ws://127.0.0.1:") {
		t.Fatalf("expected rewritten ws URL, got %q", verInfo.WebSocketDebuggerURL)
	}

	// 2. Connect as Puppeteer client
	clientConn, _, err := websocket.DefaultDialer.DialContext(ctx, verInfo.WebSocketDebuggerURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()

	if err := clientConn.WriteJSON(map[string]any{
		"id":     1,
		"method": "Target.setAutoAttach",
		"params": map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true},
	}); err != nil {
		t.Fatal(err)
	}

	// Read until we get id=1 response; ensure sess-other was filtered out and sess-iso-1 was received
	gotIsoAttach := false
	for {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID < 0 {
			t.Fatalf("internal negative ID leaked to client: %+v", msg)
		}
		if msg.Method == "Target.attachedToTarget" {
			if strings.Contains(string(msg.Params), "sess-other") {
				t.Fatalf("unrelated BrowserContext target leaked to client: %s", string(msg.Params))
			}
			if strings.Contains(string(msg.Params), "sess-iso-1") {
				gotIsoAttach = true
			}
		}
		if msg.ID == 1 {
			break
		}
	}
	if !gotIsoAttach {
		t.Fatal("expected Target.attachedToTarget for isolated session")
	}

	// 3. Send Target.createTarget without browserContextId and verify proxy injects ctx-iso-1
	if err := clientConn.WriteJSON(map[string]any{
		"id":     2,
		"method": "Target.createTarget",
		"params": map[string]any{"url": "https://example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err == nil && msg.ID == 2 {
			break
		}
	}

	mu.Lock()
	defer mu.Unlock()

	var sawCreateCtx, sawHeaders, sawUA, sawCookies, sawFetchEnable, sawInjectedTargetCtx bool
	for _, req := range recorded {
		b, _ := json.Marshal(req.Params)
		s := string(b)
		switch req.Method {
		case "Target.createBrowserContext":
			if strings.Contains(s, "http://127.0.0.1:8888") && !strings.Contains(s, "user:pass") {
				sawCreateCtx = true
			}
		case "Network.setExtraHTTPHeaders":
			if req.SessionID == "sess-iso-1" && strings.Contains(s, "X-Custom") {
				sawHeaders = true
			}
		case "Emulation.setUserAgentOverride":
			if req.SessionID == "sess-iso-1" && strings.Contains(s, "CustomUA/1.0") && strings.Contains(s, "zh-CN") {
				sawUA = true
			}
		case "Network.setCookies":
			if req.SessionID == "sess-iso-1" && strings.Contains(s, "secret-cookie") {
				sawCookies = true
			}
		case "Fetch.enable":
			if req.SessionID == "sess-iso-1" && strings.Contains(s, `"handleAuthRequests":true`) {
				sawFetchEnable = true
			}
		case "Target.createTarget":
			if strings.Contains(s, "https://example.com") && strings.Contains(s, "ctx-iso-1") {
				sawInjectedTargetCtx = true
			}
		}
	}
	if !sawCreateCtx || !sawHeaders || !sawUA || !sawCookies || !sawFetchEnable || !sawInjectedTargetCtx {
		t.Fatalf("missing expected proxy injections: createCtx=%v headers=%v ua=%v cookies=%v fetch=%v targetCtx=%v",
			sawCreateCtx, sawHeaders, sawUA, sawCookies, sawFetchEnable, sawInjectedTargetCtx)
	}
	if proxy.CookiesInjected() != 1 {
		t.Fatalf("expected CookiesInjected=1, got %d", proxy.CookiesInjected())
	}
}

func TestVirtualCDPProxyLocalStorageInjectAndCollect(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	prof := store.Profile{Name: "p-ls", TLSProfile: "chrome_146"}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}
	task := store.Task{Name: "t-ls", TaskType: "js", ProfileID: prof.ID}

	var (
		mu             sync.Mutex
		injectedScript string
		domQueries     []string
	)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *fhttp.Request) bool { return true }}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstreamBaseURL := "http://" + ln.Addr().String()
	upstreamWSURL := "ws://" + ln.Addr().String() + "/devtools/browser/upstream-ls"

	upstreamMux := fhttp.NewServeMux()
	upstreamMux.HandleFunc("/json/version", func(w fhttp.ResponseWriter, r *fhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Browser":              "Chrome/146.0",
			"webSocketDebuggerUrl": upstreamWSURL,
		})
	})
	upstreamMux.HandleFunc("/devtools/browser/upstream-ls", func(w fhttp.ResponseWriter, r *fhttp.Request) {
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
			var req cdpRequest
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			switch req.Method {
			case "Target.createBrowserContext":
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"browserContextId": "ctx-ls-1"},
				})
			case "Target.createTarget":
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"targetId": "tgt-ls-1"},
				})
			case "Target.setAutoAttach":
				_ = conn.WriteJSON(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{
						"sessionId": "sess-ls-1",
						"targetInfo": map[string]any{
							"targetId":         "tgt-ls-1",
							"type":             "page",
							"browserContextId": "ctx-ls-1",
						},
					},
				})
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{},
				})
			case "Page.addScriptToEvaluateOnNewDocument":
				b, _ := json.Marshal(req.Params)
				var p struct {
					Source string `json:"source"`
				}
				_ = json.Unmarshal(b, &p)
				mu.Lock()
				injectedScript = p.Source
				mu.Unlock()
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{"identifier": "1"}})
			case "DOMStorage.getDOMStorageItems":
				b, _ := json.Marshal(req.Params)
				var p struct {
					StorageID struct {
						SecurityOrigin string `json:"securityOrigin"`
					} `json:"storageId"`
				}
				_ = json.Unmarshal(b, &p)
				mu.Lock()
				domQueries = append(domQueries, p.StorageID.SecurityOrigin)
				mu.Unlock()
				var entries [][]string
				switch p.StorageID.SecurityOrigin {
				case "https://app.example.com":
					entries = [][]string{{"token", "updated-tok"}}
				case "https://new.example.com":
					entries = [][]string{{"session", "new-sess"}}
				}
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"entries": entries},
				})
			default:
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	})
	upstreamSrv := &fhttp.Server{Handler: upstreamMux}
	go func() { _ = upstreamSrv.Serve(ln) }()
	defer upstreamSrv.Close()

	r := NewRunner(st, nil)
	jar, _ := cookiejar.New(nil)
	cm := newCookieMatcher(r, task, prof, jar)

	initialLS := map[string]cloudcookie.LocalStorageEntry{
		"app.example.com": {
			UpdatedAt: 1000,
			Data:      map[string]string{"token": "initial-tok"},
		},
		"keep.example.com": {
			UpdatedAt: 2000,
			Data:      map[string]string{"k": "v"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proxy, err := startVirtualCDPProxy(ctx, upstreamBaseURL, prof, cm, initialLS)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	verResp, err := http.Get(proxy.BaseURL() + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	var verInfo struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	_ = json.NewDecoder(verResp.Body).Decode(&verInfo)
	verResp.Body.Close()

	clientConn, _, err := websocket.DefaultDialer.DialContext(ctx, verInfo.WebSocketDebuggerURL, nil)
	if err != nil {
		t.Fatal(err)
	}

	_ = clientConn.WriteJSON(map[string]any{
		"id":     1,
		"method": "Target.setAutoAttach",
		"params": map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true},
	})
	for {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg cdpMessage
		if json.Unmarshal(data, &msg) == nil && msg.ID == 1 {
			break
		}
	}

	_ = clientConn.WriteJSON(map[string]any{
		"id":        2,
		"sessionId": "sess-ls-1",
		"method":    "Page.navigate",
		"params":    map[string]any{"url": "https://app.example.com/checkin"},
	})
	for {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg cdpMessage
		if json.Unmarshal(data, &msg) == nil && msg.ID == 2 {
			break
		}
	}

	_ = clientConn.WriteJSON(map[string]any{
		"id":        3,
		"sessionId": "sess-ls-1",
		"method":    "Page.navigate",
		"params":    map[string]any{"url": "https://new.example.com/home"},
	})
	for {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg cdpMessage
		if json.Unmarshal(data, &msg) == nil && msg.ID == 3 {
			break
		}
	}

	// Simulate Puppeteer calling browser.disconnect() before task returns update_local_storage: true.
	_ = clientConn.Close()
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	gotScript := injectedScript
	mu.Unlock()
	if !strings.Contains(gotScript, "app.example.com") || !strings.Contains(gotScript, "initial-tok") {
		t.Fatalf("expected Page.addScriptToEvaluateOnNewDocument to inject initial localStorage, got: %q", gotScript)
	}

	collected, usedCDP, err := proxy.CollectLocalStorage(ctx)
	if err != nil {
		t.Fatalf("CollectLocalStorage: %v", err)
	}
	if !usedCDP {
		t.Fatal("expected usedCDP=true")
	}
	if collected["app.example.com"].Data["token"] != "updated-tok" {
		t.Fatalf("expected updated token for app.example.com, got %+v", collected["app.example.com"])
	}
	if collected["new.example.com"].Data["session"] != "new-sess" {
		t.Fatalf("expected session for new.example.com, got %+v", collected["new.example.com"])
	}
	if collected["keep.example.com"].UpdatedAt != 2000 || collected["keep.example.com"].Data["k"] != "v" {
		t.Fatalf("expected unvisited keep.example.com preserved, got %+v", collected["keep.example.com"])
	}
	mu.Lock()
	queriesCount := len(domQueries)
	mu.Unlock()
	if queriesCount != 2 {
		t.Fatalf("expected 2 DOMStorage queries, got %d (%v)", queriesCount, domQueries)
	}
}

func TestVirtualCDPProxyInjectsBaseDomainCookiesPerSite(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{Name: "cs-multi", Type: "cookie_store"}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []*store.CookieStoreEntry{
		{
			CookieSourceID: cs.ID,
			Domain:         ".example.com",
			Path:           "/api/v1",
			Name:           "ex_api",
			Value:          "ex-val",
		},
		{
			CookieSourceID: cs.ID,
			Domain:         "api.example.com",
			Path:           "/api/v1",
			Name:           "ex_sub",
			Value:          "sub-val",
			HostOnly:       true,
			Secure:         true,
		},
		{
			CookieSourceID: cs.ID,
			Domain:         ".other.co.uk",
			Path:           "/admin",
			Name:           "other_uk",
			Value:          "uk-val",
		},
	} {
		if err := st.UpsertCookieStoreEntry(entry); err != nil {
			t.Fatal(err)
		}
	}

	prof := store.Profile{
		Name:                  "p-multi",
		TLSProfile:            "chrome_146",
		DefaultCookieSourceID: &cs.ID,
	}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}
	task := store.Task{
		Name:        "t-multi",
		TaskType:    "js",
		FullRuntime: true,
		ProfileID:   prof.ID,
	}

	var (
		mu             sync.Mutex
		setCookiesReqs [][]map[string]any
	)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *fhttp.Request) bool { return true }}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstreamBaseURL := "http://" + ln.Addr().String()
	upstreamWSURL := "ws://" + ln.Addr().String() + "/devtools/browser/upstream-multi"

	upstreamMux := fhttp.NewServeMux()
	upstreamMux.HandleFunc("/json/version", func(w fhttp.ResponseWriter, r *fhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Browser":              "Chrome/146.0",
			"webSocketDebuggerUrl": upstreamWSURL,
		})
	})
	upstreamMux.HandleFunc("/devtools/browser/upstream-multi", func(w fhttp.ResponseWriter, r *fhttp.Request) {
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
			var req cdpRequest
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			switch req.Method {
			case "Target.createBrowserContext":
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "ctx-multi"}})
			case "Target.setAutoAttach":
				_ = conn.WriteJSON(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{
						"sessionId": "sess-multi-1",
						"targetInfo": map[string]any{
							"targetId":         "tgt-multi-1",
							"type":             "page",
							"browserContextId": "ctx-multi",
						},
					},
				})
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			case "Network.setCookies":
				var p struct {
					Cookies []map[string]any `json:"cookies"`
				}
				if b, err := json.Marshal(req.Params); err == nil {
					_ = json.Unmarshal(b, &p)
				}
				mu.Lock()
				setCookiesReqs = append(setCookiesReqs, p.Cookies)
				mu.Unlock()
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			default:
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	})
	upstreamSrv := &fhttp.Server{Handler: upstreamMux}
	go func() { _ = upstreamSrv.Serve(ln) }()
	defer upstreamSrv.Close()

	r := NewRunner(st, nil)
	jar, _ := cookiejar.New(nil)
	cm := newCookieMatcher(r, task, prof, jar)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proxy, err := startVirtualCDPProxy(ctx, upstreamBaseURL, prof, cm, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	verResp, err := http.Get(proxy.BaseURL() + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	defer verResp.Body.Close()
	var verInfo struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(verResp.Body).Decode(&verInfo); err != nil {
		t.Fatal(err)
	}

	clientConn, _, err := websocket.DefaultDialer.DialContext(ctx, verInfo.WebSocketDebuggerURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()

	sendAndWait := func(id int64, payload map[string]any) {
		payload["id"] = id
		if err := clientConn.WriteJSON(payload); err != nil {
			t.Fatal(err)
		}
		for {
			_, data, err := clientConn.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var msg cdpMessage
			if json.Unmarshal(data, &msg) == nil && msg.ID == id {
				return
			}
		}
	}

	sendAndWait(1, map[string]any{
		"method": "Target.setAutoAttach",
		"params": map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true},
	})

	// Navigate to https://www.example.com/ -> should inject ex_api and ex_sub, NOT other_uk.
	sendAndWait(2, map[string]any{
		"sessionId": "sess-multi-1",
		"method":    "Page.navigate",
		"params":    map[string]any{"url": "https://www.example.com/"},
	})
	// Navigating to another subdomain of example.com should not re-inject example.com cookies.
	sendAndWait(3, map[string]any{
		"sessionId": "sess-multi-1",
		"method":    "Page.navigate",
		"params":    map[string]any{"url": "https://app.example.com/dashboard"},
	})
	// Navigating to https://sub.other.co.uk/ -> should inject other_uk.
	sendAndWait(4, map[string]any{
		"sessionId": "sess-multi-1",
		"method":    "Page.navigate",
		"params":    map[string]any{"url": "https://sub.other.co.uk/"},
	})

	mu.Lock()
	defer mu.Unlock()
	if len(setCookiesReqs) != 2 {
		t.Fatalf("expected 2 Network.setCookies calls (one per base domain), got %d: %+v", len(setCookiesReqs), setCookiesReqs)
	}
	if len(setCookiesReqs[0]) != 2 {
		t.Fatalf("expected 2 cookies for example.com, got %+v", setCookiesReqs[0])
	}
	if len(setCookiesReqs[1]) != 1 || setCookiesReqs[1][0]["name"] != "other_uk" {
		t.Fatalf("expected only other_uk for other.co.uk, got %+v", setCookiesReqs[1])
	}
}

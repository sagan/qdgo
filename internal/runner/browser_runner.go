package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bogdanfinn/websocket"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

var (
	networkIdleQuietDuration = 500 * time.Millisecond
	networkIdleMaxWait       = 15 * time.Second
)

type cdpRequest struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type cdpEvent struct {
	Method    string
	Params    json.RawMessage
	SessionID string
}

type cdpClient struct {
	conn    *websocket.Conn
	nextID  atomic.Int64
	writeMu sync.Mutex

	pendMu  sync.Mutex
	pending map[int64]chan cdpMessage

	events   chan cdpEvent
	done     chan struct{}
	closeErr error
	once     sync.Once
}

func dialCDP(ctx context.Context, wsURL string) (*cdpClient, error) {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("connect CDP websocket %s: %w", wsURL, err)
	}
	c := &cdpClient{
		conn:    conn,
		pending: make(map[int64]chan cdpMessage),
		events:  make(chan cdpEvent, 256),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) readLoop() {
	defer c.Close()
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.closeErr = err
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID > 0 {
			c.pendMu.Lock()
			ch, ok := c.pending[msg.ID]
			if ok {
				delete(c.pending, msg.ID)
			}
			c.pendMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		if msg.Method != "" {
			select {
			case c.events <- cdpEvent{Method: msg.Method, Params: msg.Params, SessionID: msg.SessionID}:
			case <-c.done:
				return
			}
		}
	}
}

func (c *cdpClient) Close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
		c.pendMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendMu.Unlock()
	})
}

func (c *cdpClient) call(ctx context.Context, sessionID, method string, params any, result any) error {
	id := c.nextID.Add(1)
	ch := make(chan cdpMessage, 1)

	c.pendMu.Lock()
	select {
	case <-c.done:
		c.pendMu.Unlock()
		return errors.New("CDP connection closed")
	default:
		c.pending[id] = ch
	}
	c.pendMu.Unlock()

	req := cdpRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	}

	c.writeMu.Lock()
	err := c.conn.WriteJSON(req)
	c.writeMu.Unlock()
	if err != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return fmt.Errorf("CDP write %s: %w", method, err)
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return fmt.Errorf("CDP %s: connection closed", method)
		}
		if msg.Error != nil {
			return fmt.Errorf("CDP %s: %s (%d)", method, msg.Error.Message, msg.Error.Code)
		}
		if result != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, result); err != nil {
				return fmt.Errorf("CDP %s decode result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return fmt.Errorf("CDP %s: %w", method, ctx.Err())
	case <-c.done:
		return fmt.Errorf("CDP %s: connection closed", method)
	}
}

func resolveCDPWebSocketURL(ctx context.Context, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("browser CDP URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid browser CDP URL %q: %w", trimmed, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "ws" || scheme == "wss" {
		return trimmed, nil
	}
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported browser CDP URL scheme %q", u.Scheme)
	}

	versionURL := *u
	versionURL.Path = strings.TrimRight(u.Path, "/") + "/json/version"
	versionURL.RawQuery = ""
	versionURL.Fragment = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, versionURL.String(), nil)
	if err != nil {
		return "", fmt.Errorf("build CDP version request: %w", err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("query CDP /json/version at %s: %w", versionURL.String(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("CDP /json/version returned HTTP %d", resp.StatusCode)
	}

	var info struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", fmt.Errorf("decode CDP /json/version: %w", err)
	}
	if strings.TrimSpace(info.WebSocketDebuggerURL) == "" {
		return "", errors.New("CDP /json/version did not return webSocketDebuggerUrl")
	}

	wsParsed, err := url.Parse(info.WebSocketDebuggerURL)
	if err != nil {
		return "", fmt.Errorf("invalid webSocketDebuggerUrl %q: %w", info.WebSocketDebuggerURL, err)
	}
	// Preserve configured host/scheme in case Chrome reports localhost/127.0.0.1 behind a container or proxy.
	if u.Host != "" && wsParsed.Host != u.Host {
		wsParsed.Host = u.Host
		if scheme == "https" {
			wsParsed.Scheme = "wss"
		} else {
			wsParsed.Scheme = "ws"
		}
	}
	return wsParsed.String(), nil
}

// CDPVersionInfo holds browser version metadata returned by CDP Browser.getVersion.
type CDPVersionInfo struct {
	ProtocolVersion string `json:"protocolVersion"`
	Product         string `json:"product"`
	Revision        string `json:"revision"`
	UserAgent       string `json:"userAgent"`
	JSVersion       string `json:"jsVersion"`
}

// TestBrowserCDP verifies connectivity to the configured Chrome DevTools Protocol
// endpoint by resolving its WebSocket URL, dialing it, and calling Browser.getVersion.
func TestBrowserCDP(ctx context.Context, rawURL string) (CDPVersionInfo, error) {
	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	wsURL, err := resolveCDPWebSocketURL(testCtx, rawURL)
	if err != nil {
		return CDPVersionInfo{}, err
	}
	cdp, err := dialCDP(testCtx, wsURL)
	if err != nil {
		return CDPVersionInfo{}, err
	}
	defer cdp.Close()

	var info CDPVersionInfo
	if err := cdp.call(testCtx, "", "Browser.getVersion", nil, &info); err != nil {
		return CDPVersionInfo{}, err
	}
	return info, nil
}

func parseProxyForCDP(rawProxy string) (proxyServer, username, password string, err error) {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return "", "", "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid proxy_url %q: %w", trimmed, err)
	}
	// Chrome/CDP does not recognize socks5h://; Chromium's socks5:// already performs remote DNS resolution.
	if strings.EqualFold(u.Scheme, "socks5h") {
		u.Scheme = "socks5"
	}
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
		u.User = nil
	}
	return u.String(), username, password, nil
}

func isHTMLDocument(mimeType string, headers map[string]string) bool {
	ct := strings.ToLower(strings.TrimSpace(mimeType))
	if ct == "" {
		for k, v := range headers {
			if strings.EqualFold(k, "content-type") {
				ct = strings.ToLower(strings.TrimSpace(strings.Split(v, ";")[0]))
				break
			}
		}
	}
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml")
}

func formatCDPHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(headers[k])
		b.WriteByte('\n')
	}
	return b.String()
}

func toStringHeaders(raw map[string]any) map[string]string {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		out[k] = fmt.Sprint(v)
	}
	return out
}

func (r *Runner) runRealBrowserTask(
	ctx context.Context,
	cdpURL string,
	task store.Task,
	profile store.Profile,
	cookieRes resolvedCookies,
	envVars map[string]string,
	debugEnabled bool,
) (statusCode int, headersText string, respText string, scriptEval *jsReturnEval, scriptResultJSON string, debugLog string, screenshotData []byte, err error) {
	localStorageEnv := envVars[localStorageEnvKey]
	timeout := task.TimeoutSeconds
	if timeout <= 0 {
		timeout = 30
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	wsURL, err := resolveCDPWebSocketURL(runCtx, cdpURL)
	if err != nil {
		return 0, "", "", nil, "", "", nil, err
	}

	cdp, err := dialCDP(runCtx, wsURL)
	if err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	defer cdp.Close()

	proxyServer, proxyUser, proxyPass, err := parseProxyForCDP(profile.ProxyURL)
	if err != nil {
		return 0, "", "", nil, "", "", nil, err
	}

	ctxParams := map[string]any{
		"disposeOnDetach": true,
	}
	if proxyServer != "" {
		ctxParams["proxyServer"] = proxyServer
	}
	var ctxRes struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := cdp.call(runCtx, "", "Target.createBrowserContext", ctxParams, &ctxRes); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = cdp.call(cleanupCtx, "", "Target.disposeBrowserContext", map[string]any{
			"browserContextId": ctxRes.BrowserContextID,
		}, nil)
	}()

	var targetRes struct {
		TargetID string `json:"targetId"`
	}
	if err := cdp.call(runCtx, "", "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": ctxRes.BrowserContextID,
	}, &targetRes); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}

	var attachRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := cdp.call(runCtx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetRes.TargetID,
		"flatten":  true,
	}, &attachRes); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	sid := attachRes.SessionID

	if err := cdp.call(runCtx, sid, "Network.enable", map[string]any{}, nil); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	if err := cdp.call(runCtx, sid, "Page.enable", map[string]any{}, nil); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	if debugEnabled {
		defer func() {
			shotCtx, shotCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shotCancel()
			var shotRes struct {
				Data string `json:"data"`
			}
			if shotErr := cdp.call(shotCtx, sid, "Page.captureScreenshot", map[string]any{
				"format": "png",
			}, &shotRes); shotErr == nil && shotRes.Data != "" {
				if decoded, decErr := base64.StdEncoding.DecodeString(shotRes.Data); decErr == nil && len(decoded) > 0 {
					screenshotData = decoded
				}
			}
		}()
	}

	// Merge custom headers (profile first, task overrides).
	extraHeaders := make(map[string]string)
	var overrideUA string
	for k, v := range profile.CustomHeaders {
		kt := strings.TrimSpace(k)
		if kt == "" {
			continue
		}
		if strings.EqualFold(kt, "user-agent") {
			overrideUA = v
			continue
		}
		if strings.EqualFold(kt, "cookie") || strings.EqualFold(kt, "host") {
			continue
		}
		extraHeaders[kt] = v
	}
	for k, v := range task.Headers {
		kt := strings.TrimSpace(k)
		if kt == "" {
			continue
		}
		if strings.EqualFold(kt, "user-agent") {
			overrideUA = v
			continue
		}
		if strings.EqualFold(kt, "cookie") || strings.EqualFold(kt, "host") {
			continue
		}
		extraHeaders[kt] = v
	}
	if len(extraHeaders) > 0 {
		if err := cdp.call(runCtx, sid, "Network.setExtraHTTPHeaders", map[string]any{
			"headers": extraHeaders,
		}, nil); err != nil {
			return 0, "", "", nil, "", "", nil, err
		}
	}

	ua := strings.TrimSpace(profile.UserAgent)
	if overrideUA != "" {
		ua = strings.TrimSpace(overrideUA)
	}
	acceptLang := strings.TrimSpace(profile.AcceptLanguage)
	if ua != "" || acceptLang != "" {
		if ua == "" {
			var verRes struct {
				UserAgent string `json:"userAgent"`
			}
			if err := cdp.call(runCtx, "", "Browser.getVersion", nil, &verRes); err == nil && verRes.UserAgent != "" {
				ua = verRes.UserAgent
			} else {
				ua = lookupTLSPreset(profile.TLSProfile).Info.DefaultUA
			}
		}
		uaParams := map[string]any{
			"userAgent": ua,
		}
		if acceptLang != "" {
			uaParams["acceptLanguage"] = acceptLang
		}
		if err := cdp.call(runCtx, sid, "Emulation.setUserAgentOverride", uaParams, nil); err != nil {
			return 0, "", "", nil, "", "", nil, err
		}
	}

	// Inject cookies from profile's cookie source.
	if len(cookieRes.Matched) > 0 {
		cdpCookies := make([]map[string]any, 0, len(cookieRes.Matched))
		for _, c := range cookieRes.Matched {
			item := map[string]any{
				"name":     c.Name,
				"value":    c.Value,
				"path":     c.Path,
				"secure":   c.Secure,
				"httpOnly": c.HTTPOnly,
			}
			if item["path"] == "" {
				item["path"] = "/"
			}
			if c.HostOnly || strings.TrimSpace(c.Domain) == "" {
				item["url"] = task.URL
			} else {
				item["domain"] = c.Domain
			}
			if !cookieRes.FromCache && !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0 {
				item["expires"] = *c.ExpirationDate
			}
			cdpCookies = append(cdpCookies, item)
		}
		if err := cdp.call(runCtx, sid, "Network.setCookies", map[string]any{
			"cookies": cdpCookies,
		}, nil); err != nil {
			return 0, "", "", nil, "", "", nil, err
		}
	}

	// Inject localStorage before navigating so initial page scripts see it.
	var payloadLS map[string]cloudcookie.LocalStorageEntry
	if cookieRes.Payload != nil {
		payloadLS = cookieRes.Payload.LocalStorage
	}
	mergedLS := mergeLocalStorageMaps(payloadLS, parseLocalStorageEnv(localStorageEnv))
	if lsScript := buildLocalStorageInjectionScript(mergedLS); lsScript != "" {
		if err := cdp.call(runCtx, sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
			"source": lsScript,
		}, nil); err != nil {
			return 0, "", "", nil, "", "", nil, err
		}
	}

	method := strings.ToUpper(strings.TrimSpace(task.Method))
	if method == "" {
		method = http.MethodGet
	}
	proxyHasAuth := proxyUser != "" || proxyPass != ""
	needFetch := method != http.MethodGet || !task.FollowRedirects || proxyHasAuth
	if needFetch {
		var patterns []map[string]any
		if method != http.MethodGet {
			patterns = append(patterns, map[string]any{
				"resourceType": "Document",
				"requestStage": "Request",
			})
		}
		if !task.FollowRedirects {
			patterns = append(patterns, map[string]any{
				"resourceType": "Document",
				"requestStage": "Response",
			})
		}
		if len(patterns) == 0 && proxyHasAuth {
			patterns = append(patterns, map[string]any{"requestStage": "Request"})
		}
		if err := cdp.call(runCtx, sid, "Fetch.enable", map[string]any{
			"patterns":           patterns,
			"handleAuthRequests": proxyHasAuth,
		}, nil); err != nil {
			return 0, "", "", nil, "", "", nil, err
		}
	}

	var navRes struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	if err := cdp.call(runCtx, sid, "Page.navigate", map[string]any{
		"url": task.URL,
	}, &navRes); err != nil {
		return 0, "", "", nil, "", "", nil, err
	}
	if navRes.ErrorText != "" {
		return 0, "", "", nil, "", "", nil, fmt.Errorf("browser navigation error: %s", navRes.ErrorText)
	}

	var (
		docRequestID     string
		mimeType         string
		respHeaders      map[string]string
		methodOverridden bool
		redirectStopped  bool
		loadFired        bool
		inFlight         = make(map[string]struct{})
	)

	for !loadFired && !redirectStopped {
		select {
		case <-runCtx.Done():
			return statusCode, formatCDPHeaders(respHeaders), "", nil, "", "", nil, fmt.Errorf("browser page load timeout: %w", runCtx.Err())
		case <-cdp.done:
			return statusCode, formatCDPHeaders(respHeaders), "", nil, "", "", nil, errors.New("CDP connection closed during page load")
		case ev := <-cdp.events:
			if ev.SessionID != sid {
				continue
			}
			switch ev.Method {
			case "Fetch.authRequired":
				var p struct {
					RequestID string `json:"requestId"`
				}
				if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
					_ = cdp.call(runCtx, sid, "Fetch.continueWithAuth", map[string]any{
						"requestId": p.RequestID,
						"authChallengeResponse": map[string]any{
							"response": "ProvideCredentials",
							"username": proxyUser,
							"password": proxyPass,
						},
					}, nil)
				}
			case "Fetch.requestPaused":
				var p struct {
					RequestID          string `json:"requestId"`
					ResponseStatusCode int    `json:"responseStatusCode"`
					ResponseHeaders    []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"responseHeaders"`
				}
				if json.Unmarshal(ev.Params, &p) != nil || p.RequestID == "" {
					continue
				}
				if p.ResponseStatusCode > 0 {
					if !task.FollowRedirects && p.ResponseStatusCode >= 300 && p.ResponseStatusCode < 400 {
						statusCode = p.ResponseStatusCode
						respHeaders = make(map[string]string, len(p.ResponseHeaders))
						for _, h := range p.ResponseHeaders {
							respHeaders[h.Name] = h.Value
						}
						redirectStopped = true
						_ = cdp.call(runCtx, sid, "Fetch.failRequest", map[string]any{
							"requestId":   p.RequestID,
							"errorReason": "Aborted",
						}, nil)
					} else {
						_ = cdp.call(runCtx, sid, "Fetch.continueResponse", map[string]any{
							"requestId": p.RequestID,
						}, nil)
					}
					continue
				}
				contParams := map[string]any{
					"requestId": p.RequestID,
				}
				if !methodOverridden && method != http.MethodGet {
					methodOverridden = true
					contParams["method"] = method
					if task.Body != "" && method != http.MethodHead {
						contParams["postData"] = base64.StdEncoding.EncodeToString([]byte(task.Body))
					}
				}
				_ = cdp.call(runCtx, sid, "Fetch.continueRequest", contParams, nil)

			case "Network.requestWillBeSent":
				var p struct {
					RequestID string `json:"requestId"`
					Type      string `json:"type"`
				}
				if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
					if p.Type != "WebSocket" && p.Type != "EventSource" {
						inFlight[p.RequestID] = struct{}{}
					}
				}

			case "Network.responseReceived":
				var p struct {
					RequestID string `json:"requestId"`
					FrameID   string `json:"frameId"`
					Type      string `json:"type"`
					Response  struct {
						Status   int            `json:"status"`
						MimeType string         `json:"mimeType"`
						Headers  map[string]any `json:"headers"`
					} `json:"response"`
				}
				if json.Unmarshal(ev.Params, &p) == nil {
					if p.Type == "Document" && (navRes.FrameID == "" || p.FrameID == navRes.FrameID) {
						docRequestID = p.RequestID
						statusCode = p.Response.Status
						mimeType = p.Response.MimeType
						respHeaders = toStringHeaders(p.Response.Headers)
					}
				}

			case "Network.loadingFinished":
				var p struct {
					RequestID string `json:"requestId"`
				}
				if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
					delete(inFlight, p.RequestID)
				}

			case "Network.loadingFailed":
				var p struct {
					RequestID string `json:"requestId"`
					Type      string `json:"type"`
					ErrorText string `json:"errorText"`
				}
				if json.Unmarshal(ev.Params, &p) == nil {
					delete(inFlight, p.RequestID)
					if p.Type == "Document" && (p.RequestID == docRequestID || docRequestID == "") {
						if !redirectStopped {
							return statusCode, formatCDPHeaders(respHeaders), "", nil, "", "", nil, fmt.Errorf("browser request failed: %s", p.ErrorText)
						}
					}
				}

			case "Page.loadEventFired":
				loadFired = true
			}
		}
	}

	headersText = formatCDPHeaders(respHeaders)
	isHTML := isHTMLDocument(mimeType, respHeaders)

	// For HTML documents (e.g. SPAs fetching JSON after load), wait briefly for network idle
	// with a hardcoded maximum wait so background polling cannot block indefinitely.
	if !redirectStopped && isHTML {
		maxIdleTimer := time.NewTimer(networkIdleMaxWait)
		defer maxIdleTimer.Stop()

		quietTimer := time.NewTimer(networkIdleQuietDuration)
		defer quietTimer.Stop()
		if len(inFlight) > 0 {
			if !quietTimer.Stop() {
				select {
				case <-quietTimer.C:
				default:
				}
			}
		}

		stopQuiet := func() {
			if !quietTimer.Stop() {
				select {
				case <-quietTimer.C:
				default:
				}
			}
		}
		resetQuiet := func() {
			stopQuiet()
			quietTimer.Reset(networkIdleQuietDuration)
		}

		idleDone := false
		for !idleDone {
			select {
			case <-quietTimer.C:
				idleDone = true
			case <-maxIdleTimer.C:
				idleDone = true
			case <-runCtx.Done():
				return statusCode, headersText, "", nil, "", "", nil, fmt.Errorf("browser page load timeout: %w", runCtx.Err())
			case <-cdp.done:
				idleDone = true
			case ev := <-cdp.events:
				if ev.SessionID != sid {
					continue
				}
				switch ev.Method {
				case "Network.requestWillBeSent":
					var p struct {
						RequestID string `json:"requestId"`
						Type      string `json:"type"`
					}
					if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
						if p.Type != "WebSocket" && p.Type != "EventSource" {
							inFlight[p.RequestID] = struct{}{}
							stopQuiet()
						}
					}
				case "Network.loadingFinished", "Network.loadingFailed":
					var p struct {
						RequestID string `json:"requestId"`
					}
					if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
						delete(inFlight, p.RequestID)
						if len(inFlight) == 0 {
							resetQuiet()
						}
					}
				}
			}
		}
	}

	if !redirectStopped {
		if strings.TrimSpace(task.Script) != "" {
			processEnv := buildRealBrowserProcessEnv(envVars, task, profile)
			var scriptErr error
			scriptEval, scriptResultJSON, scriptErr = evalRealBrowserScript(runCtx, cdp, sid, navRes.FrameID, task.Script, processEnv)
			if scriptErr != nil {
				if debugEnabled {
					debugLog = formatRealBrowserDebugLog(cdpURL, method, task.URL, cookieRes.Count, proxyServer, ua, extraHeaders, statusCode, mimeType, isHTML, headersText, respText, scriptResultJSON)
				}
				return statusCode, headersText, "", nil, scriptResultJSON, debugLog, nil, scriptErr
			}
			if task.ID > 0 && scriptEval != nil {
				applyRealBrowserScriptEffects(runCtx, r, cdp, sid, task.ID, scriptEval)
			}
		}

		if isHTML {
			var evalRes struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
				ExceptionDetails any `json:"exceptionDetails"`
			}
			if err := cdp.call(runCtx, sid, "Runtime.evaluate", map[string]any{
				"expression":    `document.documentElement ? document.documentElement.innerHTML : (document.body ? document.body.innerHTML : "")`,
				"returnByValue": true,
			}, &evalRes); err != nil {
				return statusCode, headersText, "", scriptEval, scriptResultJSON, "", nil, fmt.Errorf("read DOM innerHTML: %w", err)
			}
			respText = evalRes.Result.Value
		} else if docRequestID != "" {
			var bodyRes struct {
				Body          string `json:"body"`
				Base64Encoded bool   `json:"base64Encoded"`
			}
			if err := cdp.call(runCtx, sid, "Network.getResponseBody", map[string]any{
				"requestId": docRequestID,
			}, &bodyRes); err == nil {
				if bodyRes.Base64Encoded {
					if decoded, decErr := base64.StdEncoding.DecodeString(bodyRes.Body); decErr == nil {
						respText = string(decoded)
					}
				} else {
					respText = bodyRes.Body
				}
			}
		}
	}

	if debugEnabled {
		debugLog = formatRealBrowserDebugLog(cdpURL, method, task.URL, cookieRes.Count, proxyServer, ua, extraHeaders, statusCode, mimeType, isHTML, headersText, respText, scriptResultJSON)
	}

	return statusCode, headersText, respText, scriptEval, scriptResultJSON, debugLog, screenshotData, nil
}

const isolatedWorldName = "qdgo"

const isolatedWorldBootstrapJS = `(() => {
  let nextId = 1;
  const pending = new Map();
  const queue = [];
  let waiter = null;

  Object.defineProperty(globalThis, "__qdgo_cdp_resolve", {
    value: (id, ok, payload) => {
      const entry = pending.get(id);
      if (!entry) return;
      pending.delete(id);
      if (ok) entry.resolve(payload);
      else entry.reject(new Error(typeof payload === "string" ? payload : JSON.stringify(payload)));
    },
    configurable: false,
    enumerable: false,
    writable: false,
  });

  Object.defineProperty(globalThis, "__qdgo_next_request", {
    value: () => {
      if (queue.length > 0) return queue.shift();
      return new Promise((resolve) => {
        waiter = resolve;
      });
    },
    configurable: false,
    enumerable: false,
    writable: false,
  });

  function callHost(req) {
    return new Promise((resolve, reject) => {
      const id = nextId++;
      pending.set(id, { resolve, reject });
      try {
        const raw = JSON.stringify({ id, ...req });
        if (waiter) {
          const w = waiter;
          waiter = null;
          w(raw);
        } else {
          queue.push(raw);
        }
      } catch (err) {
        pending.delete(id);
        reject(err);
      }
    });
  }

  const cdpCall = (method, params = {}) => callHost({ kind: "cdp", method, params });
  const cdpEval = (expression) => callHost({ kind: "eval", expression: String(expression) });

  const Input = {
    dispatchMouseEvent: (params) => cdpCall("Input.dispatchMouseEvent", params),
    dispatchKeyEvent: (params) => cdpCall("Input.dispatchKeyEvent", params),
    insertText: (textOrParams) =>
      cdpCall("Input.insertText", typeof textOrParams === "string" ? { text: textOrParams } : textOrParams),
  };

  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  function getEl(selector) {
    const el = document.querySelector(selector);
    if (!el) throw new Error("Element not found for selector: " + selector);
    return el;
  }

  function isVisible(el) {
    const style = window.getComputedStyle(el);
    if (style.visibility === "hidden" || style.display === "none") return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  }

  function getCenter(el, offset) {
    el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
    const rect = el.getBoundingClientRect();
    return {
      x: rect.left + (offset && typeof offset.x === "number" ? offset.x : rect.width / 2),
      y: rect.top + (offset && typeof offset.y === "number" ? offset.y : rect.height / 2),
    };
  }

  const SPECIAL_KEYS = {
    Enter: { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, text: "\r" },
    Tab: { key: "Tab", code: "Tab", windowsVirtualKeyCode: 9 },
    Escape: { key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 },
    Backspace: { key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 },
    Delete: { key: "Delete", code: "Delete", windowsVirtualKeyCode: 46 },
    ArrowUp: { key: "ArrowUp", code: "ArrowUp", windowsVirtualKeyCode: 38 },
    ArrowDown: { key: "ArrowDown", code: "ArrowDown", windowsVirtualKeyCode: 40 },
    ArrowLeft: { key: "ArrowLeft", code: "ArrowLeft", windowsVirtualKeyCode: 37 },
    ArrowRight: { key: "ArrowRight", code: "ArrowRight", windowsVirtualKeyCode: 39 },
    Home: { key: "Home", code: "Home", windowsVirtualKeyCode: 36 },
    End: { key: "End", code: "End", windowsVirtualKeyCode: 35 },
    PageUp: { key: "PageUp", code: "PageUp", windowsVirtualKeyCode: 33 },
    PageDown: { key: "PageDown", code: "PageDown", windowsVirtualKeyCode: 34 },
    Space: { key: " ", code: "Space", windowsVirtualKeyCode: 32, text: " " },
    " ": { key: " ", code: "Space", windowsVirtualKeyCode: 32, text: " " },
  };

  function resolveKey(key) {
    if (SPECIAL_KEYS[key]) return SPECIAL_KEYS[key];
    if (key.length === 1) {
      const code = key.toUpperCase().charCodeAt(0);
      const isLetter = code >= 65 && code <= 90;
      const isDigit = code >= 48 && code <= 57;
      return {
        key,
        code: isLetter ? "Key" + key.toUpperCase() : isDigit ? "Digit" + key : "",
        windowsVirtualKeyCode: code,
        text: key,
      };
    }
    return { key };
  }

  let mouseX = 0;
  let mouseY = 0;

  const mouse = {
    async move(x, y, options = {}) {
      const steps = Math.max(1, options.steps || 1);
      const startX = mouseX;
      const startY = mouseY;
      for (let i = 1; i <= steps; i++) {
        mouseX = startX + ((x - startX) * i) / steps;
        mouseY = startY + ((y - startY) * i) / steps;
        await Input.dispatchMouseEvent({ type: "mouseMoved", x: mouseX, y: mouseY });
      }
    },
    async down(options = {}) {
      await Input.dispatchMouseEvent({
        type: "mousePressed",
        x: mouseX,
        y: mouseY,
        button: options.button || "left",
        clickCount: options.clickCount || 1,
      });
    },
    async up(options = {}) {
      await Input.dispatchMouseEvent({
        type: "mouseReleased",
        x: mouseX,
        y: mouseY,
        button: options.button || "left",
        clickCount: options.clickCount || 1,
      });
    },
    async click(x, y, options = {}) {
      const button = options.button || "left";
      const clickCount = options.clickCount || 1;
      const delay = options.delay || 0;
      await mouse.move(x, y);
      await mouse.down({ button, clickCount });
      if (delay > 0) await sleep(delay);
      await mouse.up({ button, clickCount });
    },
  };

  const keyboard = {
    async down(key) {
      const def = resolveKey(key);
      await Input.dispatchKeyEvent({
        type: def.text ? "keyDown" : "rawKeyDown",
        key: def.key,
        code: def.code,
        windowsVirtualKeyCode: def.windowsVirtualKeyCode,
        text: def.text,
      });
    },
    async up(key) {
      const def = resolveKey(key);
      await Input.dispatchKeyEvent({
        type: "keyUp",
        key: def.key,
        code: def.code,
        windowsVirtualKeyCode: def.windowsVirtualKeyCode,
      });
    },
    async press(key, options = {}) {
      await keyboard.down(key);
      if (options.delay > 0) await sleep(options.delay);
      await keyboard.up(key);
    },
    async insertText(text) {
      await Input.insertText(String(text));
    },
    async type(text, options = {}) {
      const str = String(text);
      const delay = options.delay || 0;
      if (delay <= 0) {
        await Input.insertText(str);
        return;
      }
      for (const ch of str) {
        await keyboard.press(ch);
        await sleep(delay);
      }
    },
  };

  const page = {
    mouse,
    keyboard,
    waitForTimeout: sleep,
    evaluate(fnOrExpr, ...args) {
      if (typeof fnOrExpr === "function") {
        const serializedArgs = args.map((a) => JSON.stringify(a)).join(",");
        return cdpEval("(" + fnOrExpr.toString() + ")(" + serializedArgs + ")");
      }
      return cdpEval(fnOrExpr);
    },
    async waitForSelector(selector, options = {}) {
      const timeout = typeof options.timeout === "number" ? options.timeout : 30000;
      const visible = Boolean(options.visible);
      const deadline = Date.now() + timeout;
      while (true) {
        const el = document.querySelector(selector);
        if (el && (!visible || isVisible(el))) return el;
        if (Date.now() >= deadline) {
          throw new Error("Timeout waiting for selector: " + selector);
        }
        await sleep(50);
      }
    },
    focus(selector) {
      getEl(selector).focus();
    },
    async hover(selector) {
      const { x, y } = getCenter(getEl(selector));
      await mouse.move(x, y);
    },
    async click(selector, options = {}) {
      const { x, y } = getCenter(getEl(selector), options.offset);
      await mouse.click(x, y, options);
    },
    async dblclick(selector, options = {}) {
      const { x, y } = getCenter(getEl(selector), options.offset);
      const button = options.button || "left";
      await mouse.move(x, y);
      await mouse.down({ button, clickCount: 1 });
      await mouse.up({ button, clickCount: 1 });
      await mouse.down({ button, clickCount: 2 });
      await mouse.up({ button, clickCount: 2 });
    },
    async fill(selector, value) {
      const el = getEl(selector);
      el.focus();
      if ("value" in el) {
        el.value = "";
        el.dispatchEvent(new Event("input", { bubbles: true }));
      }
      await Input.insertText(String(value));
    },
    async type(selector, text, options = {}) {
      await page.click(selector);
      await keyboard.type(text, options);
    },
    async press(selectorOrKey, keyOrOptions, options) {
      if (typeof keyOrOptions === "string") {
        await page.click(selectorOrKey);
        await keyboard.press(keyOrOptions, options);
      } else {
        await keyboard.press(selectorOrKey, keyOrOptions);
      }
    },
  };

  globalThis.cdpCall = cdpCall;
  globalThis.cdpEval = cdpEval;
  globalThis.Input = Input;
  globalThis.page = page;
  globalThis.sleep = sleep;
})();`

func buildRealBrowserProcessEnv(envVars map[string]string, task store.Task, profile store.Profile) map[string]string {
	merged := make(map[string]string, len(envVars)+8)
	for k, v := range envVars {
		merged[k] = v
	}
	merged["PROFILE_ID"] = fmt.Sprintf("%d", profile.ID)
	merged["PROFILE_NAME"] = profile.Name
	merged["PROFILE_TLS"] = profile.TLSProfile
	merged["PROFILE_USER_AGENT"] = profile.UserAgent
	merged["PROFILE_ACCEPT_LANGUAGE"] = profile.AcceptLanguage
	merged["TASK_ID"] = fmt.Sprintf("%d", task.ID)
	merged["TASK_NAME"] = task.Name
	merged["TASK_URL"] = task.URL
	return merged
}

func evalRealBrowserScript(ctx context.Context, cdp *cdpClient, sid string, frameID string, script string, processEnv map[string]string) (*jsReturnEval, string, error) {
	if frameID == "" {
		var treeRes struct {
			FrameTree struct {
				Frame struct {
					ID string `json:"id"`
				} `json:"frame"`
			} `json:"frameTree"`
		}
		if err := cdp.call(ctx, sid, "Page.getFrameTree", nil, &treeRes); err == nil {
			frameID = treeRes.FrameTree.Frame.ID
		}
	}
	var isoRes struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	if err := cdp.call(ctx, sid, "Page.createIsolatedWorld", map[string]any{
		"frameId":   frameID,
		"worldName": isolatedWorldName,
	}, &isoRes); err != nil {
		return nil, "", fmt.Errorf("browser script error: createIsolatedWorld: %w", err)
	}

	var bootRes struct {
		ExceptionDetails *cdpExceptionDetails `json:"exceptionDetails"`
	}
	if err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"contextId":  isoRes.ExecutionContextID,
		"expression": isolatedWorldBootstrapJS,
	}, &bootRes); err != nil {
		return nil, "", fmt.Errorf("browser script error: bootstrap isolated world: %w", err)
	}
	if bootRes.ExceptionDetails != nil {
		return nil, "", fmt.Errorf("browser script error: bootstrap isolated world: %s", formatCDPException(bootRes.ExceptionDetails))
	}
	envJSON, err := json.Marshal(processEnv)
	if err != nil {
		return nil, "", fmt.Errorf("browser script error: marshal process.env: %w", err)
	}
	var envBootRes struct {
		ExceptionDetails *cdpExceptionDetails `json:"exceptionDetails"`
	}
	if err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"contextId":  isoRes.ExecutionContextID,
		"expression": fmt.Sprintf("globalThis.process = globalThis.process || {}; globalThis.process.env = %s;", string(envJSON)),
	}, &envBootRes); err != nil {
		return nil, "", fmt.Errorf("browser script error: inject process.env: %w", err)
	}
	if envBootRes.ExceptionDetails != nil {
		return nil, "", fmt.Errorf("browser script error: inject process.env: %s", formatCDPException(envBootRes.ExceptionDetails))
	}

	evalCtx, evalCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-evalCtx.Done():
				return
			case <-cdp.done:
				return
			case <-cdp.events:
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			if evalCtx.Err() != nil {
				return
			}
			var nextRes struct {
				Result struct {
					Type  string `json:"type"`
					Value string `json:"value"`
				} `json:"result"`
			}
			if err := cdp.call(evalCtx, sid, "Runtime.evaluate", map[string]any{
				"contextId":     isoRes.ExecutionContextID,
				"expression":    "globalThis.__qdgo_next_request()",
				"awaitPromise":  true,
				"returnByValue": true,
			}, &nextRes); err != nil {
				return
			}
			if nextRes.Result.Value == "" {
				return
			}
			wg.Add(1)
			go func(rawPayload string) {
				defer wg.Done()
				handleIsolatedWorldBindingCall(evalCtx, cdp, sid, isoRes.ExecutionContextID, rawPayload)
			}(nextRes.Result.Value)
		}
	}()

	var scriptEvalRes struct {
		Result struct {
			Type        string          `json:"type"`
			Subtype     string          `json:"subtype"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *cdpExceptionDetails `json:"exceptionDetails"`
	}
	err = cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"contextId":     isoRes.ExecutionContextID,
		"expression":    script,
		"awaitPromise":  true,
		"returnByValue": true,
	}, &scriptEvalRes)
	evalCancel()
	wg.Wait()

	if err != nil {
		return nil, "", fmt.Errorf("browser script error: %w", err)
	}
	if scriptEvalRes.ExceptionDetails != nil {
		return nil, "", fmt.Errorf("browser script error: %s", formatCDPException(scriptEvalRes.ExceptionDetails))
	}

	var scriptResultJSON string
	var retVal any
	if len(scriptEvalRes.Result.Value) > 0 {
		scriptResultJSON = compactUnescapedJSON(scriptEvalRes.Result.Value)
		_ = json.Unmarshal(scriptEvalRes.Result.Value, &retVal)
	} else if scriptEvalRes.Result.Type != "" && scriptEvalRes.Result.Type != "undefined" && scriptEvalRes.Result.Description != "" {
		scriptResultJSON = marshalUnescapedJSON(scriptEvalRes.Result.Description)
		retVal = scriptEvalRes.Result.Description
	}

	ev := evalAnyReturnValue(retVal)
	return &ev, scriptResultJSON, nil
}

// compactUnescapedJSON re-serializes JSON with UseNumber and SetEscapeHTML(false)
// so CDP \uXXXX escapes (such as CJK characters) render as readable UTF-8 in logs.
func compactUnescapedJSON(raw json.RawMessage) string {
	var val any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&val); err == nil {
		if out := marshalUnescapedJSON(val); out != "" {
			return out
		}
	}
	var compactBuf bytes.Buffer
	if json.Compact(&compactBuf, raw) == nil {
		return compactBuf.String()
	}
	return strings.TrimSpace(string(raw))
}

func marshalUnescapedJSON(val any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(val) != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

type cdpExceptionDetails struct {
	Text      string `json:"text"`
	Exception *struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		Description string `json:"description"`
		Value       any    `json:"value"`
	} `json:"exception"`
}

func formatCDPException(exDetails *cdpExceptionDetails) string {
	errMsg := strings.TrimSpace(exDetails.Text)
	if ex := exDetails.Exception; ex != nil {
		if strings.TrimSpace(ex.Description) != "" {
			errMsg = strings.TrimSpace(ex.Description)
		} else if ex.Value != nil {
			errMsg = fmt.Sprint(ex.Value)
		}
	}
	if errMsg == "" {
		return "script execution failed"
	}
	return errMsg
}

func handleIsolatedWorldBindingCall(ctx context.Context, cdp *cdpClient, sid string, isoCtxID int64, rawPayload string) {
	var req struct {
		ID         int64           `json:"id"`
		Kind       string          `json:"kind"`
		Method     string          `json:"method"`
		Params     json.RawMessage `json:"params"`
		Expression string          `json:"expression"`
	}
	if err := json.Unmarshal([]byte(rawPayload), &req); err != nil || req.ID <= 0 {
		return
	}

	ok := true
	payloadExpr := "undefined"

	if req.Kind == "eval" {
		var mainEvalRes struct {
			Result struct {
				Type        string          `json:"type"`
				Value       json.RawMessage `json:"value"`
				Description string          `json:"description"`
			} `json:"result"`
			ExceptionDetails *cdpExceptionDetails `json:"exceptionDetails"`
		}
		if err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
			"expression":    req.Expression,
			"awaitPromise":  true,
			"returnByValue": true,
		}, &mainEvalRes); err != nil {
			ok = false
			b, _ := json.Marshal(err.Error())
			payloadExpr = string(b)
		} else if mainEvalRes.ExceptionDetails != nil {
			ok = false
			b, _ := json.Marshal(formatCDPException(mainEvalRes.ExceptionDetails))
			payloadExpr = string(b)
		} else if len(mainEvalRes.Result.Value) > 0 {
			payloadExpr = string(mainEvalRes.Result.Value)
		} else if mainEvalRes.Result.Type != "" && mainEvalRes.Result.Type != "undefined" && mainEvalRes.Result.Description != "" {
			b, _ := json.Marshal(mainEvalRes.Result.Description)
			payloadExpr = string(b)
		}
	} else {
		var paramsAny any
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &paramsAny)
		}
		var rawResult json.RawMessage
		if err := cdp.call(ctx, sid, req.Method, paramsAny, &rawResult); err != nil {
			ok = false
			b, _ := json.Marshal(err.Error())
			payloadExpr = string(b)
		} else if len(rawResult) > 0 {
			payloadExpr = string(rawResult)
		}
	}

	resolveExpr := fmt.Sprintf("globalThis.__qdgo_cdp_resolve(%d, %t, %s)", req.ID, ok, payloadExpr)
	_ = cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"contextId":  isoCtxID,
		"expression": resolveExpr,
	}, nil)
}

func applyRealBrowserScriptEffects(ctx context.Context, r *Runner, cdp *cdpClient, sid string, taskID int64, ret *jsReturnEval) {
	if len(ret.UpdateEnv) > 0 {
		if err := r.store.MergeTaskEnv(taskID, ret.UpdateEnv); err != nil {
			ret.Message = fmt.Sprintf("%s (update_env error: %v)", ret.Message, err)
		}
	}
	if ret.ClearLocalStorage {
		if err := r.store.DeleteTaskEnvKeys(taskID, []string{localStorageEnvKey}); err != nil {
			ret.Message = fmt.Sprintf("%s (clear_local_storage error: %v)", ret.Message, err)
		}
	} else if ret.UpdateLocalStorage {
		host, data, lsErr := collectBrowserPageLocalStorage(ctx, cdp, sid)
		if lsErr != nil {
			ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, lsErr)
		} else if host != "" {
			if len(data) == 0 {
				if err := r.store.DeleteTaskEnvKeys(taskID, []string{localStorageEnvKey}); err != nil {
					ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, err)
				}
			} else {
				lsMap := map[string]cloudcookie.LocalStorageEntry{
					host: {
						UpdatedAt: time.Now().UnixMilli(),
						Data:      data,
					},
				}
				if lsBytes, mErr := json.Marshal(lsMap); mErr == nil {
					if err := r.store.MergeTaskEnv(taskID, map[string]string{localStorageEnvKey: string(lsBytes)}); err != nil {
						ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, err)
					}
				}
			}
		}
	}
	if ret.ClearCookies {
		_ = r.store.ClearTaskCookieCache(taskID)
	} else if ret.UpdateCookies {
		if payload, cErr := collectBrowserCookiesPayload(ctx, cdp, sid); cErr == nil && payload != nil {
			if b, mErr := json.Marshal(payload); mErr == nil {
				_ = r.store.SetTaskCookieCache(taskID, selfManagedCookieSourceID, string(b))
			}
		}
	}
}

func collectBrowserPageLocalStorage(ctx context.Context, cdp *cdpClient, sid string) (string, map[string]string, error) {
	var evalRes struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression":    `(() => { const data = {}; for (let i = 0; i < window.localStorage.length; i++) { const k = window.localStorage.key(i); data[k] = window.localStorage.getItem(k); } return JSON.stringify({ host: window.location.hostname || "", data }); })()`,
		"returnByValue": true,
	}, &evalRes); err != nil {
		return "", nil, err
	}
	var parsed struct {
		Host string            `json:"host"`
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(evalRes.Result.Value), &parsed); err != nil {
		return "", nil, err
	}
	return cloudcookie.NormalizeDomain(parsed.Host), parsed.Data, nil
}

func collectBrowserCookiesPayload(ctx context.Context, cdp *cdpClient, sid string) (*cloudcookie.SlotDataPayload, error) {
	var cookiesRes struct {
		Cookies []struct {
			Name     string  `json:"name"`
			Value    string  `json:"value"`
			Domain   string  `json:"domain"`
			Path     string  `json:"path"`
			Expires  float64 `json:"expires"`
			HTTPOnly bool    `json:"httpOnly"`
			Secure   bool    `json:"secure"`
			SameSite string  `json:"sameSite"`
			Session  bool    `json:"session"`
		} `json:"cookies"`
	}
	if err := cdp.call(ctx, sid, "Network.getAllCookies", nil, &cookiesRes); err != nil {
		return nil, err
	}
	payload := &cloudcookie.SlotDataPayload{
		Cookies: make(map[string][]cloudcookie.SerializedCookie),
	}
	for _, c := range cookiesRes.Cookies {
		host := cloudcookie.NormalizeDomain(c.Domain)
		if host == "" {
			continue
		}
		sc := cloudcookie.SerializedCookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Secure:   c.Secure,
			HTTPOnly: c.HTTPOnly,
			Session:  c.Session || c.Expires <= 0,
			HostOnly: !strings.HasPrefix(c.Domain, "."),
		}
		if c.SameSite != "" {
			sc.SameSite = strings.ToLower(c.SameSite)
		}
		if !sc.Session && c.Expires > 0 {
			exp := c.Expires
			sc.ExpirationDate = &exp
		}
		payload.Cookies[host] = append(payload.Cookies[host], sc)
	}
	return payload, nil
}

func formatRealBrowserDebugLog(
	cdpURL string,
	method string,
	targetURL string,
	cookiesUsed int,
	proxyServer string,
	ua string,
	extraHeaders map[string]string,
	statusCode int,
	mimeType string,
	isHTML bool,
	headersText string,
	body string,
	scriptResultJSON string,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== REAL BROWSER (CDP: %s) ===\n", cdpURL)
	fmt.Fprintf(&b, "%s %s\n", method, targetURL)
	fmt.Fprintf(&b, "Cookies Injected: %d\n", cookiesUsed)
	if proxyServer != "" {
		fmt.Fprintf(&b, "Proxy: %s\n", proxyServer)
	}
	if ua != "" {
		fmt.Fprintf(&b, "User-Agent: %s\n", ua)
	}
	if len(extraHeaders) > 0 {
		b.WriteString(formatCDPHeaders(extraHeaders))
	}

	if scriptResultJSON != "" {
		fmt.Fprintf(&b, "\n=== SCRIPT RESULT ===\n%s\n", scriptResultJSON)
	}

	fmt.Fprintf(&b, "\n=== RESPONSE ===\n")
	fmt.Fprintf(&b, "HTTP %d", statusCode)
	if mimeType != "" {
		fmt.Fprintf(&b, " (%s)", mimeType)
	}
	if isHTML {
		b.WriteString(" [DOM innerHTML]")
	}
	b.WriteByte('\n')
	if headersText != "" {
		b.WriteString(headersText)
	}
	b.WriteByte('\n')

	bodyBytes := []byte(body)
	truncated := false
	if len(bodyBytes) > maxDebugBodyBytes {
		truncated = true
		bodyBytes = truncateUTF8Bytes(bodyBytes, maxDebugBodyBytes)
	}
	b.Write(bodyBytes)
	if truncated {
		fmt.Fprintf(&b, "\n...[body truncated at %d bytes]", maxDebugBodyBytes)
	}
	return b.String()
}

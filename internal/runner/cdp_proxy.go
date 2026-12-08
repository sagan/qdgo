package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/websocket"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

// virtualCDPProxy exposes a local HTTP+WebSocket CDP endpoint that proxies to
// the configured upstream browser CDP URL while isolating each task in its own
// BrowserContext and automatically injecting Profile proxy, headers, UA, and cookies.
type virtualCDPProxy struct {
	upstreamRawURL      string
	profile             store.Profile
	cm                  *cookieMatcher
	initialLocalStorage map[string]cloudcookie.LocalStorageEntry
	runCtx              context.Context

	httpSrv   *fhttp.Server
	baseURL   string
	wsURL     string
	closeOnce sync.Once

	mu           sync.Mutex
	activeConns  []*cdpProxySession
	cookiesCount atomic.Int64
}

func startVirtualCDPProxy(runCtx context.Context, upstreamRawURL string, profile store.Profile, cm *cookieMatcher, initialLocalStorage map[string]cloudcookie.LocalStorageEntry) (*virtualCDPProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen virtual CDP proxy: %w", err)
	}
	addr := ln.Addr().String()
	p := &virtualCDPProxy{
		upstreamRawURL:      strings.TrimSpace(upstreamRawURL),
		profile:             profile,
		cm:                  cm,
		initialLocalStorage: mergeLocalStorageMaps(initialLocalStorage, nil),
		runCtx:              runCtx,
		baseURL:             "http://" + addr,
		wsURL:               "ws://" + addr + "/devtools/browser/qdgo",
	}

	mux := fhttp.NewServeMux()
	mux.HandleFunc("/json/version", p.handleVersion)
	mux.HandleFunc("/json/list", p.handleList)
	mux.HandleFunc("/json", p.handleList)
	mux.HandleFunc("/devtools/", p.handleWS)

	p.httpSrv = &fhttp.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = p.httpSrv.Serve(ln)
	}()
	return p, nil
}

func (p *virtualCDPProxy) BaseURL() string {
	return p.baseURL
}

func (p *virtualCDPProxy) CookiesInjected() int {
	return int(p.cookiesCount.Load())
}

func (p *virtualCDPProxy) Close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		conns := append([]*cdpProxySession(nil), p.activeConns...)
		p.activeConns = nil
		p.mu.Unlock()

		for _, s := range conns {
			s.Close()
		}
		if p.httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = p.httpSrv.Shutdown(ctx)
		}
	})
}

func (p *virtualCDPProxy) handleVersion(w fhttp.ResponseWriter, r *fhttp.Request) {
	info := map[string]any{
		"Browser":              "Chrome/qdgo-proxy",
		"Protocol-Version":     "1.3",
		"webSocketDebuggerUrl": p.wsURL,
	}

	if u, err := url.Parse(p.upstreamRawURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		verURL := *u
		verURL.Path = strings.TrimRight(u.Path, "/") + "/json/version"
		verURL.RawQuery = ""
		verURL.Fragment = ""
		req, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, verURL.String(), nil)
		if reqErr == nil {
			client := &http.Client{Timeout: 10 * time.Second}
			if resp, doErr := client.Do(req); doErr == nil {
				defer resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					var upstream map[string]any
					if json.NewDecoder(io.LimitReader(resp.Body, 1024*1024)).Decode(&upstream) == nil && upstream != nil {
						upstream["webSocketDebuggerUrl"] = p.wsURL
						info = upstream
					}
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

func (p *virtualCDPProxy) handleList(w fhttp.ResponseWriter, r *fhttp.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("[]"))
}

var cdpUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *fhttp.Request) bool { return true },
}

func (p *virtualCDPProxy) handleWS(w fhttp.ResponseWriter, r *fhttp.Request) {
	upstreamWSURL, err := resolveCDPWebSocketURL(r.Context(), p.upstreamRawURL)
	if err != nil {
		fhttp.Error(w, err.Error(), fhttp.StatusBadGateway)
		return
	}

	upstreamConn, _, err := websocket.DefaultDialer.DialContext(r.Context(), upstreamWSURL, nil)
	if err != nil {
		fhttp.Error(w, fmt.Sprintf("dial upstream CDP: %v", err), fhttp.StatusBadGateway)
		return
	}

	clientConn, err := cdpUpgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = upstreamConn.Close()
		return
	}

	sess := newCDPProxySession(p, clientConn, upstreamConn)
	if err := sess.initIsolatedContext(p.runCtx); err != nil {
		sess.Close()
		return
	}

	p.mu.Lock()
	p.activeConns = append(p.activeConns, sess)
	p.mu.Unlock()

	sess.run()
}

type cdpProxySession struct {
	proxy        *virtualCDPProxy
	clientConn   *websocket.Conn
	upstreamConn *websocket.Conn

	clientWriteMu   sync.Mutex
	upstreamWriteMu sync.Mutex

	nextInternalID atomic.Int64
	pendMu         sync.Mutex
	internalPend   map[int64]chan cdpMessage

	isolatedCtxID      string
	proxyUser          string
	proxyPass          string
	proxyHasAuth       bool
	cookiesInjected     atomic.Bool
	cookiesInjectMu     sync.Mutex
	injectedBaseDomains map[string]struct{}
	firstTargetURLMu   sync.Mutex
	firstTargetURL     string
	firstPageSessionID string
	injectedSessions   sync.Map // sessionId -> struct{}
	lsInjectedSessions sync.Map // sessionId -> struct{}
	knownTargets       sync.Map // targetId -> browserContextId
	pageSessions       sync.Map // sessionId -> targetId
	sessionURLs        sync.Map // sessionId -> currentURL
	visitedOriginsMu   sync.Mutex
	visitedOrigins     map[string]string // origin -> normalized hostname

	upstreamOutCh   chan upstreamFrame
	done            chan struct{}
	clientClosed    atomic.Bool
	clientCloseOnce sync.Once
	closeOnce       sync.Once
}

type upstreamFrame struct {
	data []byte
	msg  cdpMessage
}

func newCDPProxySession(proxy *virtualCDPProxy, clientConn, upstreamConn *websocket.Conn) *cdpProxySession {
	s := &cdpProxySession{
		proxy:          proxy,
		clientConn:     clientConn,
		upstreamConn:   upstreamConn,
		internalPend:   make(map[int64]chan cdpMessage),
		visitedOrigins: make(map[string]string),
		upstreamOutCh:  make(chan upstreamFrame, 256),
		done:           make(chan struct{}),
	}
	go s.readUpstreamLoop()
	go s.processUpstreamLoop()
	return s
}

func (s *cdpProxySession) closeClient() {
	s.clientCloseOnce.Do(func() {
		s.clientClosed.Store(true)
		_ = s.clientConn.Close()
	})
}

func (s *cdpProxySession) Close() {
	s.closeOnce.Do(func() {
		if s.isolatedCtxID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = s.callUpstream(ctx, "", "Target.disposeBrowserContext", map[string]any{
				"browserContextId": s.isolatedCtxID,
			}, nil)
			cancel()
		}
		close(s.done)
		s.closeClient()
		_ = s.upstreamConn.Close()

		s.pendMu.Lock()
		for id, ch := range s.internalPend {
			close(ch)
			delete(s.internalPend, id)
		}
		s.pendMu.Unlock()
	})
}

func (s *cdpProxySession) writeClient(data []byte) error {
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	return s.clientConn.WriteMessage(websocket.TextMessage, data)
}

func (s *cdpProxySession) writeUpstream(data []byte) error {
	s.upstreamWriteMu.Lock()
	defer s.upstreamWriteMu.Unlock()
	return s.upstreamConn.WriteMessage(websocket.TextMessage, data)
}

func (s *cdpProxySession) callUpstream(ctx context.Context, sessionID, method string, params any, result any) error {
	id := -s.nextInternalID.Add(1)
	ch := make(chan cdpMessage, 1)

	s.pendMu.Lock()
	select {
	case <-s.done:
		s.pendMu.Unlock()
		return fmt.Errorf("CDP proxy session closed")
	default:
		s.internalPend[id] = ch
	}
	s.pendMu.Unlock()

	req := cdpRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	}
	raw, err := json.Marshal(req)
	if err != nil {
		s.pendMu.Lock()
		delete(s.internalPend, id)
		s.pendMu.Unlock()
		return err
	}

	if err := s.writeUpstream(raw); err != nil {
		s.pendMu.Lock()
		delete(s.internalPend, id)
		s.pendMu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		s.pendMu.Lock()
		delete(s.internalPend, id)
		s.pendMu.Unlock()
		return ctx.Err()
	case msg, ok := <-ch:
		if !ok {
			return fmt.Errorf("CDP proxy session closed")
		}
		if msg.Error != nil {
			return fmt.Errorf("CDP %s error (%d): %s", method, msg.Error.Code, msg.Error.Message)
		}
		if result != nil && len(msg.Result) > 0 {
			return json.Unmarshal(msg.Result, result)
		}
		return nil
	}
}

func (s *cdpProxySession) initIsolatedContext(ctx context.Context) error {
	proxyServer, proxyUser, proxyPass, err := parseProxyForCDP(s.proxy.profile.ProxyURL)
	if err != nil {
		return err
	}
	s.proxyUser = proxyUser
	s.proxyPass = proxyPass
	s.proxyHasAuth = proxyUser != "" || proxyPass != ""

	ctxParams := map[string]any{
		"disposeOnDetach": true,
	}
	if proxyServer != "" {
		ctxParams["proxyServer"] = proxyServer
	}
	var ctxRes struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := s.callUpstream(ctx, "", "Target.createBrowserContext", ctxParams, &ctxRes); err != nil {
		return err
	}
	s.isolatedCtxID = ctxRes.BrowserContextID

	// Pre-create one blank page in the isolated context so browser.pages() returns a ready page.
	var targetRes struct {
		TargetID string `json:"targetId"`
	}
	if err := s.callUpstream(ctx, "", "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": s.isolatedCtxID,
	}, &targetRes); err == nil && targetRes.TargetID != "" {
		s.knownTargets.Store(targetRes.TargetID, s.isolatedCtxID)
	}
	return nil
}

func (s *cdpProxySession) configurePageSession(ctx context.Context, sessionID string, targetURL string) {
	if sessionID == "" {
		return
	}
	if _, loaded := s.injectedSessions.LoadOrStore(sessionID, struct{}{}); loaded {
		return
	}

	_ = s.callUpstream(ctx, sessionID, "Network.enable", map[string]any{}, nil)
	_ = s.callUpstream(ctx, sessionID, "Page.enable", map[string]any{}, nil)

	extraHeaders := make(map[string]string)
	var overrideUA string
	for k, v := range s.proxy.profile.CustomHeaders {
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
		_ = s.callUpstream(ctx, sessionID, "Network.setExtraHTTPHeaders", map[string]any{
			"headers": extraHeaders,
		}, nil)
	}

	ua := strings.TrimSpace(s.proxy.profile.UserAgent)
	if overrideUA != "" {
		ua = strings.TrimSpace(overrideUA)
	}
	acceptLang := strings.TrimSpace(s.proxy.profile.AcceptLanguage)
	if ua != "" || acceptLang != "" {
		if ua == "" {
			var verRes struct {
				UserAgent string `json:"userAgent"`
			}
			if err := s.callUpstream(ctx, "", "Browser.getVersion", nil, &verRes); err == nil && verRes.UserAgent != "" {
				ua = verRes.UserAgent
			} else {
				ua = lookupTLSPreset(s.proxy.profile.TLSProfile).Info.DefaultUA
			}
		}
		uaParams := map[string]any{"userAgent": ua}
		if acceptLang != "" {
			uaParams["acceptLanguage"] = acceptLang
		}
		_ = s.callUpstream(ctx, sessionID, "Emulation.setUserAgentOverride", uaParams, nil)
	}

	// Defer cookie injection until we know the first real HTTP/HTTPS URL being opened,
	// so CloudCookie slot selection (slot = 0 / initial slot = -1) can match against it.
	s.firstTargetURLMu.Lock()
	if s.firstPageSessionID == "" {
		s.firstPageSessionID = sessionID
	}
	s.firstTargetURLMu.Unlock()
	if navURL := s.pickInitialNavigationURL(targetURL); navURL != "" {
		s.ensureCookiesInjected(ctx, sessionID, navURL)
	} else if s.cookiesInjected.Load() {
		s.injectLocalStorageForSession(ctx, sessionID)
	}

	if s.proxyHasAuth {
		_ = s.callUpstream(ctx, sessionID, "Fetch.enable", map[string]any{
			"patterns":           []map[string]any{{"requestStage": "Request"}},
			"handleAuthRequests": true,
		}, nil)
	}
}

func buildCDPCookies(cookies []cloudcookie.SerializedCookie, fallbackURL string, fromCache bool) []map[string]any {
	if len(cookies) == 0 {
		return nil
	}
	nowUnix := float64(time.Now().Unix())
	out := make([]map[string]any, 0, len(cookies))
	for _, c := range cookies {
		if c.Name == "" {
			continue
		}
		if !fromCache && !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0 && *c.ExpirationDate <= nowUnix {
			continue
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		item := map[string]any{
			"name":     c.Name,
			"value":    c.Value,
			"path":     path,
			"secure":   c.Secure,
			"httpOnly": c.HTTPOnly,
		}
		if c.HostOnly || strings.TrimSpace(c.Domain) == "" {
			host := cloudcookie.NormalizeDomain(c.Domain)
			if host != "" {
				scheme := "http"
				if c.Secure {
					scheme = "https"
				}
				item["url"] = scheme + "://" + host + path
			} else if fallbackURL != "" {
				item["url"] = fallbackURL
			} else {
				continue
			}
		} else {
			item["domain"] = c.Domain
		}
		if !fromCache && !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0 {
			item["expires"] = *c.ExpirationDate
		}
		out = append(out, item)
	}
	return out
}

func (s *cdpProxySession) readUpstreamLoop() {
	defer s.Close()
	for {
		_, data, err := s.upstreamConn.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}

		// Internal command response (negative ID) must be delivered immediately
		// without blocking readUpstreamLoop so callUpstream never deadlocks.
		if msg.ID < 0 {
			s.pendMu.Lock()
			ch, ok := s.internalPend[msg.ID]
			if ok {
				delete(s.internalPend, msg.ID)
			}
			s.pendMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}

		select {
		case s.upstreamOutCh <- upstreamFrame{data: data, msg: msg}:
		case <-s.done:
			return
		}
	}
}

func (s *cdpProxySession) processUpstreamLoop() {
	for {
		select {
		case <-s.done:
			return
		case frame := <-s.upstreamOutCh:
			if frame.msg.ID == 0 && frame.msg.Method != "" {
				if s.handleUpstreamEvent(frame.msg) {
					continue
				}
			}
			if s.clientClosed.Load() {
				continue
			}
			if err := s.writeClient(frame.data); err != nil {
				s.closeClient()
			}
		}
	}
}

// handleUpstreamEvent returns true if the event was consumed internally and should not be forwarded.
func (s *cdpProxySession) handleUpstreamEvent(msg cdpMessage) bool {
	switch msg.Method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		var p struct {
			TargetInfo struct {
				TargetID         string `json:"targetId"`
				Type             string `json:"type"`
				URL              string `json:"url"`
				BrowserContextID string `json:"browserContextId"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.TargetInfo.TargetID != "" {
			if p.TargetInfo.BrowserContextID != "" {
				s.knownTargets.Store(p.TargetInfo.TargetID, p.TargetInfo.BrowserContextID)
			}
			if s.isolatedCtxID != "" && p.TargetInfo.BrowserContextID != "" && p.TargetInfo.BrowserContextID != s.isolatedCtxID {
				return true
			}
			if p.TargetInfo.Type == "page" || p.TargetInfo.Type == "" {
				s.recordVisitedURL(p.TargetInfo.URL)
			}
		}

	case "Target.targetDestroyed":
		var p struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.TargetID != "" {
			if ctxID, ok := s.knownTargets.LoadAndDelete(p.TargetID); ok {
				if s.isolatedCtxID != "" && ctxID != s.isolatedCtxID {
					return true
				}
			}
		}

	case "Target.attachedToTarget":
		var p struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID         string `json:"targetId"`
				Type             string `json:"type"`
				URL              string `json:"url"`
				BrowserContextID string `json:"browserContextId"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(msg.Params, &p) == nil {
			if p.TargetInfo.TargetID != "" && p.TargetInfo.BrowserContextID != "" {
				s.knownTargets.Store(p.TargetInfo.TargetID, p.TargetInfo.BrowserContextID)
			}
			if s.isolatedCtxID != "" && p.TargetInfo.BrowserContextID != "" && p.TargetInfo.BrowserContextID != s.isolatedCtxID {
				return true
			}
			if p.SessionID != "" && (p.TargetInfo.Type == "page" || p.TargetInfo.Type == "") {
				if p.TargetInfo.TargetID != "" {
					s.pageSessions.Store(p.SessionID, p.TargetInfo.TargetID)
				}
				if p.TargetInfo.URL != "" {
					s.sessionURLs.Store(p.SessionID, p.TargetInfo.URL)
					s.recordVisitedURL(p.TargetInfo.URL)
				}
				s.configurePageSession(s.proxy.runCtx, p.SessionID, p.TargetInfo.URL)
			}
		}

	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.SessionID != "" {
			s.pageSessions.Delete(p.SessionID)
			s.sessionURLs.Delete(p.SessionID)
		}

	case "Page.frameNavigated":
		if msg.SessionID != "" {
			var p struct {
				Frame struct {
					ParentID string `json:"parentId"`
					URL      string `json:"url"`
				} `json:"frame"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.Frame.ParentID == "" && p.Frame.URL != "" {
				s.sessionURLs.Store(msg.SessionID, p.Frame.URL)
				s.recordVisitedURL(p.Frame.URL)
			}
		}

	case "Fetch.requestPaused":
		if s.proxyHasAuth && msg.SessionID != "" {
			var p struct {
				RequestID string `json:"requestId"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.RequestID != "" {
				go func(sid, reqID string) {
					_ = s.callUpstream(s.proxy.runCtx, sid, "Fetch.continueRequest", map[string]any{
						"requestId": reqID,
					}, nil)
				}(msg.SessionID, p.RequestID)
				return true
			}
		}

	case "Fetch.authRequired":
		if s.proxyHasAuth && msg.SessionID != "" {
			var p struct {
				RequestID string `json:"requestId"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.RequestID != "" {
				go func(sid, reqID string) {
					_ = s.callUpstream(s.proxy.runCtx, sid, "Fetch.continueWithAuth", map[string]any{
						"requestId": reqID,
						"authChallengeResponse": map[string]any{
							"response": "ProvideCredentials",
							"username": s.proxyUser,
							"password": s.proxyPass,
						},
					}, nil)
				}(msg.SessionID, p.RequestID)
				return true
			}
		}
	}
	return false
}

func (s *cdpProxySession) run() {
	defer s.closeClient()
	for {
		msgType, data, err := s.clientConn.ReadMessage()
		if err != nil {
			return
		}
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		rewritten := s.rewriteClientCommand(data)
		s.maybeInjectCookiesForClientCommand(rewritten)
		if err := s.writeUpstream(rewritten); err != nil {
			return
		}
	}
}

func isHTTPNavigationURL(rawURL string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

func (s *cdpProxySession) setFirstTargetURL(rawURL string) {
	if !isHTTPNavigationURL(rawURL) {
		return
	}
	s.firstTargetURLMu.Lock()
	if s.firstTargetURL == "" {
		s.firstTargetURL = rawURL
	}
	s.firstTargetURLMu.Unlock()
}

func (s *cdpProxySession) pickInitialNavigationURL(targetURL string) string {
	if isHTTPNavigationURL(targetURL) {
		s.setFirstTargetURL(targetURL)
		return targetURL
	}
	s.firstTargetURLMu.Lock()
	defer s.firstTargetURLMu.Unlock()
	return s.firstTargetURL
}

func (s *cdpProxySession) recordVisitedURL(rawURL string) {
	origin, host, ok := extractOriginAndHost(rawURL)
	if !ok {
		return
	}
	s.visitedOriginsMu.Lock()
	if s.visitedOrigins == nil {
		s.visitedOrigins = make(map[string]string)
	}
	s.visitedOrigins[origin] = host
	s.visitedOriginsMu.Unlock()
}

func (s *cdpProxySession) effectiveLocalStorage() map[string]cloudcookie.LocalStorageEntry {
	if s.proxy == nil {
		return nil
	}
	var payloadLS map[string]cloudcookie.LocalStorageEntry
	if s.proxy.cm != nil && s.proxy.cm.payload != nil {
		payloadLS = s.proxy.cm.payload.LocalStorage
	}
	return mergeLocalStorageMaps(payloadLS, s.proxy.initialLocalStorage)
}

func (s *cdpProxySession) injectLocalStorageForSession(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	lsScript := buildLocalStorageInjectionScript(s.effectiveLocalStorage())
	if lsScript == "" {
		return
	}
	if _, loaded := s.lsInjectedSessions.LoadOrStore(sessionID, struct{}{}); loaded {
		return
	}
	_ = s.callUpstream(ctx, sessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source": lsScript,
	}, nil)
}

func (s *cdpProxySession) ensureCookiesInjected(ctx context.Context, sessionID, targetURL string) {
	if s.proxy == nil || sessionID == "" {
		return
	}
	baseDomain := cloudcookie.ExtractBaseDomainFromURL(targetURL)
	s.cookiesInjectMu.Lock()
	if s.injectedBaseDomains == nil {
		s.injectedBaseDomains = make(map[string]struct{})
	}
	_, alreadyInjected := s.injectedBaseDomains[baseDomain]
	if !alreadyInjected && baseDomain != "" && s.proxy.cm != nil {
		if err := s.proxy.cm.ensureLoadedForBaseDomain(ctx, targetURL); err == nil && s.proxy.cm.payload != nil {
			var (
				matched  []cloudcookie.SerializedCookie
				matchErr error
			)
			if s.proxy.cm.fromCache {
				matched, matchErr = cloudcookie.MatchCookiesForBaseDomainIgnoreExpiration(s.proxy.cm.payload, targetURL)
			} else {
				matched, matchErr = cloudcookie.MatchCookiesForBaseDomain(s.proxy.cm.payload, targetURL)
			}
			if matchErr == nil && len(matched) > 0 {
				cdpCookies := buildCDPCookies(matched, targetURL, s.proxy.cm.fromCache)
				if len(cdpCookies) > 0 {
					if err := s.callUpstream(ctx, sessionID, "Network.setCookies", map[string]any{
						"cookies": cdpCookies,
					}, nil); err == nil {
						s.proxy.cookiesCount.Add(int64(len(cdpCookies)))
						s.proxy.cm.recordMatchedCookies(matched)
					}
				}
			}
		}
	}
	if baseDomain != "" {
		s.injectedBaseDomains[baseDomain] = struct{}{}
	}
	s.cookiesInjected.Store(true)
	s.cookiesInjectMu.Unlock()
	s.injectLocalStorageForSession(ctx, sessionID)
}

func (s *cdpProxySession) maybeInjectCookiesForClientCommand(data []byte) {
	if s.proxy == nil {
		return
	}
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil {
		return
	}
	method, _ := raw["method"].(string)
	if method != "Page.navigate" && method != "Target.createTarget" {
		return
	}
	params, _ := raw["params"].(map[string]any)
	if params == nil {
		return
	}
	urlStr, _ := params["url"].(string)
	if !isHTTPNavigationURL(urlStr) {
		return
	}
	s.recordVisitedURL(urlStr)
	s.setFirstTargetURL(urlStr)
	sessionID, _ := raw["sessionId"].(string)
	if sessionID == "" {
		s.firstTargetURLMu.Lock()
		sessionID = s.firstPageSessionID
		s.firstTargetURLMu.Unlock()
	}
	if method == "Page.navigate" && sessionID != "" {
		s.sessionURLs.Store(sessionID, urlStr)
	}
	if sessionID != "" {
		s.ensureCookiesInjected(s.proxy.runCtx, sessionID, urlStr)
	}
}

func (s *cdpProxySession) rewriteClientCommand(data []byte) []byte {
	if s.isolatedCtxID == "" {
		return data
	}
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil {
		return data
	}
	method, _ := raw["method"].(string)
	if method == "Target.createTarget" {
		params, _ := raw["params"].(map[string]any)
		if params == nil {
			params = make(map[string]any)
		}
		if existingCtx, _ := params["browserContextId"].(string); existingCtx == "" {
			params["browserContextId"] = s.isolatedCtxID
			raw["params"] = params
			if b, err := json.Marshal(raw); err == nil {
				return b
			}
		}
	}
	return data
}

func (s *cdpProxySession) snapshotVisitedOrigins() map[string]string {
	s.visitedOriginsMu.Lock()
	defer s.visitedOriginsMu.Unlock()
	if len(s.visitedOrigins) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.visitedOrigins))
	for k, v := range s.visitedOrigins {
		out[k] = v
	}
	return out
}

func (s *cdpProxySession) ensureDOMStorageSession(ctx context.Context) (string, error) {
	var candidate string
	s.pageSessions.Range(func(k, _ any) bool {
		if sid, ok := k.(string); ok && sid != "" {
			if err := s.callUpstream(ctx, sid, "DOMStorage.enable", map[string]any{}, nil); err == nil {
				candidate = sid
				return false
			}
		}
		return true
	})
	if candidate != "" {
		return candidate, nil
	}
	if s.isolatedCtxID == "" {
		return "", fmt.Errorf("no isolated browser context")
	}
	var targetRes struct {
		TargetID string `json:"targetId"`
	}
	if err := s.callUpstream(ctx, "", "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": s.isolatedCtxID,
	}, &targetRes); err != nil {
		return "", err
	}
	var attachRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.callUpstream(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetRes.TargetID,
		"flatten":  true,
	}, &attachRes); err != nil {
		return "", err
	}
	if err := s.callUpstream(ctx, attachRes.SessionID, "DOMStorage.enable", map[string]any{}, nil); err != nil {
		return "", err
	}
	return attachRes.SessionID, nil
}

func (s *cdpProxySession) queryOriginLocalStorage(ctx context.Context, domSessionID, origin string) (map[string]string, error) {
	var res struct {
		Entries [][]string `json:"entries"`
	}
	err := s.callUpstream(ctx, domSessionID, "DOMStorage.getDOMStorageItems", map[string]any{
		"storageId": map[string]any{
			"securityOrigin": origin,
			"isLocalStorage": true,
		},
	}, &res)
	if err == nil {
		data := make(map[string]string, len(res.Entries))
		for _, pair := range res.Entries {
			if len(pair) >= 2 {
				data[pair[0]] = pair[1]
			}
		}
		return data, nil
	}

	// Fallback: if an active page session is currently on this origin, evaluate window.localStorage directly.
	var matchingSessionID string
	s.sessionURLs.Range(func(k, v any) bool {
		sid, _ := k.(string)
		rawURL, _ := v.(string)
		if sid != "" && rawURL != "" {
			if o, _, ok := extractOriginAndHost(rawURL); ok && o == origin {
				matchingSessionID = sid
				return false
			}
		}
		return true
	})
	if matchingSessionID == "" {
		return nil, err
	}
	var evalRes struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	evalErr := s.callUpstream(ctx, matchingSessionID, "Runtime.evaluate", map[string]any{
		"expression":    `(() => { const o = {}; for (let i = 0; i < window.localStorage.length; i++) { const k = window.localStorage.key(i); o[k] = window.localStorage.getItem(k); } return JSON.stringify(o); })()`,
		"returnByValue": true,
	}, &evalRes)
	if evalErr != nil {
		return nil, err
	}
	var data map[string]string
	if unmarshalErr := json.Unmarshal([]byte(evalRes.Result.Value), &data); unmarshalErr != nil {
		return nil, unmarshalErr
	}
	return data, nil
}

// CollectLocalStorage queries current localStorage via CDP for all HTTP/HTTPS origins
// visited through this proxy and merges them with initialLocalStorage.
// The boolean return value reports whether any CDP webpage origins were visited.
func (p *virtualCDPProxy) CollectLocalStorage(ctx context.Context) (map[string]cloudcookie.LocalStorageEntry, bool, error) {
	p.mu.Lock()
	conns := append([]*cdpProxySession(nil), p.activeConns...)
	p.mu.Unlock()

	if len(conns) == 0 {
		return nil, false, nil
	}

	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	collected := make(map[string]cloudcookie.LocalStorageEntry)
	clearedHosts := make(map[string]bool)
	visitedAny := false
	nowMs := time.Now().UnixMilli()

	for _, s := range conns {
		origins := s.snapshotVisitedOrigins()
		if len(origins) == 0 {
			continue
		}
		visitedAny = true
		domSID, err := s.ensureDOMStorageSession(queryCtx)
		if err != nil {
			continue
		}
		for origin, host := range origins {
			data, qErr := s.queryOriginLocalStorage(queryCtx, domSID, origin)
			if qErr != nil {
				continue
			}
			if len(data) == 0 {
				clearedHosts[host] = true
				delete(collected, host)
				continue
			}
			delete(clearedHosts, host)
			updatedAt := nowMs
			if existing, ok := p.initialLocalStorage[host]; ok && existing.UpdatedAt > 0 && localStorageDataEqual(existing.Data, data) {
				updatedAt = existing.UpdatedAt
			}
			collected[host] = cloudcookie.LocalStorageEntry{
				UpdatedAt: updatedAt,
				Data:      data,
			}
		}
	}

	if !visitedAny {
		return nil, false, nil
	}

	merged := mergeLocalStorageMaps(p.initialLocalStorage, nil)
	if merged == nil {
		merged = make(map[string]cloudcookie.LocalStorageEntry)
	}
	for host := range clearedHosts {
		delete(merged, host)
	}
	for host, entry := range collected {
		merged[host] = entry
	}
	return merged, true, nil
}

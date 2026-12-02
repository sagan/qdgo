package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	stdhttp "net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

const maxJSFetchBodyBytes = 10 * 1024 * 1024 // 10 MiB
const selfManagedCookieSourceID int64 = -1

type jsEventLoop struct {
	mu      sync.Mutex
	queue   []func()
	notify  chan struct{}
	pending int

	nextTimerID int
	timers      map[int]*time.Timer
}

func newJSEventLoop() *jsEventLoop {
	return &jsEventLoop{
		notify: make(chan struct{}, 1),
		timers: make(map[int]*time.Timer),
	}
}

func (l *jsEventLoop) enqueue(fn func()) {
	l.mu.Lock()
	l.queue = append(l.queue, fn)
	l.mu.Unlock()
	select {
	case l.notify <- struct{}{}:
	default:
	}
}

func (l *jsEventLoop) drain() []func() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) == 0 {
		return nil
	}
	items := l.queue
	l.queue = nil
	return items
}

func (l *jsEventLoop) addPending(delta int) {
	l.mu.Lock()
	l.pending += delta
	l.mu.Unlock()
}

func (l *jsEventLoop) pendingCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pending
}

func (l *jsEventLoop) cancelAllTimers() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, t := range l.timers {
		t.Stop()
		delete(l.timers, id)
	}
}

// writeOnlyCookieJar wraps a CookieJar so responses update the underlying jar
// without injecting jar cookies into requests that specify an explicit Cookie header.
type writeOnlyCookieJar struct {
	jar http.CookieJar
}

func (w *writeOnlyCookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	w.jar.SetCookies(u, cookies)
}

func (w *writeOnlyCookieJar) Cookies(u *url.URL) []*http.Cookie {
	return nil
}

// cookieMatcher caches the loaded cookie payload for a single task execution
// and seeds the per-execution CookieJar.
type cookieMatcher struct {
	runner  *Runner
	task    store.Task
	profile store.Profile
	jar     http.CookieJar

	once             sync.Once
	loadErr          error
	hasCS            bool
	isCloudCookie    bool
	cookieSourceID   int64
	cookieSourceSlot int32
	fromCache        bool
	selfCached       bool
	payload          *cloudcookie.SlotDataPayload

	mu             sync.Mutex
	matchedCookies []cloudcookie.SerializedCookie
}

func newCookieMatcher(r *Runner, task store.Task, profile store.Profile, jar http.CookieJar) *cookieMatcher {
	return &cookieMatcher{runner: r, task: task, profile: profile, jar: jar}
}

func (cm *cookieMatcher) collectedCookies() []cloudcookie.SerializedCookie {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	out := make([]cloudcookie.SerializedCookie, len(cm.matchedCookies))
	copy(out, cm.matchedCookies)
	return out
}

func seedJarFromPayload(jar http.CookieJar, payload *cloudcookie.SlotDataPayload, ignoreExpiration bool) {
	if jar == nil || payload == nil {
		return
	}
	nowUnix := float64(time.Now().Unix())
	for _, list := range payload.Cookies {
		for _, c := range list {
			if c.Name == "" || c.Domain == "" {
				continue
			}
			if !ignoreExpiration && !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0 && *c.ExpirationDate <= nowUnix {
				continue
			}
			host := cloudcookie.NormalizeDomain(c.Domain)
			if host == "" {
				continue
			}
			scheme := "http"
			if c.Secure {
				scheme = "https"
			}
			cookiePath := c.Path
			if cookiePath == "" {
				cookiePath = "/"
			}
			u := &url.URL{
				Scheme: scheme,
				Host:   host,
				Path:   cookiePath,
			}
			hc := &http.Cookie{
				Name:     c.Name,
				Value:    c.Value,
				Path:     cookiePath,
				Secure:   c.Secure,
				HttpOnly: c.HTTPOnly,
			}
			// fhttp/cookiejar rejects a non-empty Domain attribute for IP hosts.
			if !c.HostOnly && net.ParseIP(host) == nil {
				hc.Domain = host
			}
			if !ignoreExpiration && !c.Session && c.ExpirationDate != nil && *c.ExpirationDate > 0 {
				sec := int64(*c.ExpirationDate)
				nsec := int64((*c.ExpirationDate - float64(sec)) * 1e9)
				hc.Expires = time.Unix(sec, nsec)
			}
			jar.SetCookies(u, []*http.Cookie{hc})
		}
	}
}

func (cm *cookieMatcher) ensureLoaded(ctx context.Context, targetURL string) error {
	cm.once.Do(func() {
		if strings.TrimSpace(targetURL) == "" {
			targetURL = cm.task.URL
		}
		if cm.task.ID > 0 {
			cachedCSID, cachedJSON, stale, err := cm.runner.store.GetTaskCookieCache(cm.task.ID)
			if err == nil && !stale && cachedCSID < 0 && cachedJSON != "" {
				var payload cloudcookie.SlotDataPayload
				if json.Unmarshal([]byte(cachedJSON), &payload) == nil {
					cm.hasCS = true
					cm.fromCache = true
					cm.selfCached = true
					cm.payload = &payload
					seedJarFromPayload(cm.jar, cm.payload, true)
					return
				}
			}
		}
		csID := cm.profile.DefaultCookieSourceID
		if csID == nil || *csID <= 0 {
			return
		}
		cs, err := cm.runner.store.GetCookieSource(*csID)
		if err != nil {
			cm.loadErr = err
			return
		}
		switch cs.Type {
		case "none":
			return
		case "cookie_store":
			entries, err := cm.runner.store.ListCookieStoreEntries(cs.ID)
			if err != nil {
				cm.loadErr = err
				return
			}
			if len(entries) == 0 {
				return
			}
			payload := &cloudcookie.SlotDataPayload{
				Cookies: make(map[string][]cloudcookie.SerializedCookie),
			}
			for _, e := range entries {
				var expPtr *float64
				session := e.ExpiresAt <= 0
				if !session {
					v := float64(e.ExpiresAt)
					expPtr = &v
				}
				norm := cloudcookie.NormalizeDomain(e.Domain)
				payload.Cookies[norm] = append(payload.Cookies[norm], cloudcookie.SerializedCookie{
					Name:           e.Name,
					Value:          e.Value,
					Domain:         e.Domain,
					Path:           e.Path,
					Secure:         e.Secure,
					HTTPOnly:       e.HTTPOnly,
					HostOnly:       e.HostOnly,
					Session:        session,
					ExpirationDate: expPtr,
				})
			}
			cm.hasCS = true
			cm.payload = payload
		case "cloudcookie":
			payload, fromCache, err := cm.runner.loadCloudCookiePayloadWithCache(ctx, cm.task, cs, targetURL)
			if err != nil {
				cm.loadErr = err
				return
			}
			cm.hasCS = true
			cm.isCloudCookie = true
			cm.cookieSourceID = cs.ID
			cm.cookieSourceSlot = cs.Slot
			cm.fromCache = fromCache
			cm.payload = payload
		default:
			cm.loadErr = fmt.Errorf("unsupported cookie source type %q", cs.Type)
		}
		if cm.loadErr == nil && cm.hasCS && cm.payload != nil {
			seedJarFromPayload(cm.jar, cm.payload, cm.fromCache)
		}
	})
	return cm.loadErr
}

func (cm *cookieMatcher) recordMatchedForURL(rawURL string) {
	if !cm.isCloudCookie || cm.fromCache || cm.payload == nil {
		return
	}
	matched, err := cloudcookie.MatchCookiesForURL(cm.payload, rawURL)
	if err != nil || len(matched) == 0 {
		return
	}
	cm.mu.Lock()
	cm.matchedCookies = append(cm.matchedCookies, matched...)
	cm.mu.Unlock()
}

type jsRunResult struct {
	Success     bool
	HTTPStatus  int
	CookiesUsed int
	Message     string
	Snippet     string
	DebugLog    string
}

func (r *Runner) runJSTask(ctx context.Context, task store.Task, profile store.Profile, envVars map[string]string, debugEnabled bool) jsRunResult {
	timeout := task.TimeoutSeconds
	if timeout <= 0 {
		timeout = 30
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	vm := goja.New()
	loop := newJSEventLoop()
	defer loop.cancelAllTimers()

	// Interrupt VM if context is canceled or times out.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-runCtx.Done():
			vm.Interrupt(runCtx.Err())
		case <-stopWatch:
		}
	}()

	var (
		consoleBuf  strings.Builder
		debugBuf    strings.Builder
		lastStatus  int
		cookiesUsed int
		jarURLs     []*url.URL
		jarURLSeen  = make(map[string]struct{})
		stateMu     sync.Mutex
	)

	recordJarURL := func(u *url.URL) {
		if u == nil || u.Host == "" {
			return
		}
		key := u.Scheme + "://" + u.Host + u.Path
		stateMu.Lock()
		defer stateMu.Unlock()
		if _, ok := jarURLSeen[key]; ok {
			return
		}
		jarURLSeen[key] = struct{}{}
		uCopy := *u
		jarURLs = append(jarURLs, &uCopy)
	}

	appendDebug := func(entry string) {
		if !debugEnabled || entry == "" {
			return
		}
		stateMu.Lock()
		defer stateMu.Unlock()
		if debugBuf.Len() >= 2*maxDebugBodyBytes {
			return
		}
		if debugBuf.Len() > 0 {
			debugBuf.WriteString("\n----------------------------------------\n\n")
		}
		debugBuf.WriteString(entry)
	}

	appendConsole := func(level string, args []goja.Value) {
		stateMu.Lock()
		defer stateMu.Unlock()
		if consoleBuf.Len() > 64*1024 {
			return
		}
		if consoleBuf.Len() > 0 {
			consoleBuf.WriteByte('\n')
		}
		if level != "log" {
			consoleBuf.WriteByte('[')
			consoleBuf.WriteString(level)
			consoleBuf.WriteString("] ")
		}
		for i, a := range args {
			if i > 0 {
				consoleBuf.WriteByte(' ')
			}
			consoleBuf.WriteString(formatGojaValue(vm, a))
		}
	}

	// Install console
	consoleObj := vm.NewObject()
	for _, lvl := range []string{"log", "info", "warn", "error", "debug"} {
		level := lvl
		_ = consoleObj.Set(level, func(call goja.FunctionCall) goja.Value {
			appendConsole(level, call.Arguments)
			return goja.Undefined()
		})
	}
	_ = vm.Set("console", consoleObj)

	// Install atob / btoa
	_ = vm.Set("btoa", func(call goja.FunctionCall) goja.Value {
		s := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			s = call.Arguments[0].String()
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString([]byte(s)))
	})
	_ = vm.Set("atob", func(call goja.FunctionCall) goja.Value {
		s := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			s = call.Arguments[0].String()
		}
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(string(b))
	})

	// Install setTimeout / clearTimeout
	_ = vm.Set("setTimeout", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue(0)
		}
		fn, ok := goja.AssertFunction(call.Arguments[0])
		if !ok {
			return vm.ToValue(0)
		}
		var delayMs int64
		if len(call.Arguments) > 1 {
			delayMs = call.Arguments[1].ToInteger()
		}
		if delayMs < 0 {
			delayMs = 0
		}
		var cbArgs []goja.Value
		if len(call.Arguments) > 2 {
			cbArgs = append([]goja.Value(nil), call.Arguments[2:]...)
		}

		loop.mu.Lock()
		loop.nextTimerID++
		id := loop.nextTimerID
		loop.pending++
		t := time.AfterFunc(time.Duration(delayMs)*time.Millisecond, func() {
			loop.enqueue(func() {
				loop.mu.Lock()
				_, exists := loop.timers[id]
				delete(loop.timers, id)
				loop.pending--
				loop.mu.Unlock()
				if exists && runCtx.Err() == nil {
					_, _ = fn(goja.Undefined(), cbArgs...)
				}
			})
		})
		loop.timers[id] = t
		loop.mu.Unlock()
		return vm.ToValue(id)
	})
	_ = vm.Set("clearTimeout", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Undefined()
		}
		id := int(call.Arguments[0].ToInteger())
		loop.mu.Lock()
		if t, ok := loop.timers[id]; ok {
			if t.Stop() {
				loop.pending--
			}
			delete(loop.timers, id)
		}
		loop.mu.Unlock()
		return goja.Undefined()
	})

	// Install Headers, URL, URLSearchParams helpers
	installWebGlobals(vm)

	// Install env, profile, task globals
	ocrSrv, err := startLocalOCRServer(runCtx, r.store.GetSettings)
	if err != nil {
		return jsRunResult{
			Success: false,
			Message: fmt.Sprintf("start OCR server error: %v", err),
		}
	}
	defer ocrSrv.Close()
	ocrURL := ocrSrv.URL()

	processObj := vm.NewObject()
	envObj := vm.NewObject()
	for k, v := range envVars {
		envObj.Set(k, v)
	}
	if _, ok := envVars["OCR_URL"]; !ok && ocrURL != "" {
		envObj.Set("OCR_URL", ocrURL)
	}
	envObj.Set("PROFILE_ID", fmt.Sprintf("%d", profile.ID))
	envObj.Set("PROFILE_NAME", profile.Name)
	envObj.Set("PROFILE_TLS", profile.TLSProfile)
	envObj.Set("PROFILE_USER_AGENT", profile.UserAgent)
	envObj.Set("PROFILE_ACCEPT_LANGUAGE", profile.AcceptLanguage)
	envObj.Set("TASK_ID", fmt.Sprintf("%d", task.ID))
	envObj.Set("TASK_NAME", task.Name)
	envObj.Set("TASK_URL", task.URL)
	processObj.Set("env", envObj)
	vm.Set("process", processObj)

	// Prepare per-execution CookieJar, TLS clients, and cookie matcher for fetch
	preset := lookupTLSPreset(profile.TLSProfile)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return jsRunResult{
			Success: false,
			Message: fmt.Sprintf("cookie jar init error: %v", err),
		}
	}
	cm := newCookieMatcher(r, task, profile, jar)

	newTLSClient := func(followRedirects bool, explicitCookie bool) (tls_client.HttpClient, error) {
		var clientJar http.CookieJar = jar
		if explicitCookie {
			clientJar = &writeOnlyCookieJar{jar: jar}
		}
		opts := []tls_client.HttpClientOption{
			tls_client.WithTimeoutSeconds(timeout),
			tls_client.WithClientProfile(preset.Profile),
			tls_client.WithCookieJar(clientJar),
		}
		if !followRedirects {
			opts = append(opts, tls_client.WithNotFollowRedirects())
		}
		if strings.TrimSpace(profile.ProxyURL) != "" {
			opts = append(opts, tls_client.WithProxyUrl(strings.TrimSpace(profile.ProxyURL)))
		}
		return tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	}

	type clientKey struct {
		follow         bool
		explicitCookie bool
	}
	var (
		clientMu sync.Mutex
		clients  = make(map[clientKey]tls_client.HttpClient)
	)
	getClient := func(follow bool, explicitCookie bool) (tls_client.HttpClient, error) {
		key := clientKey{follow: follow, explicitCookie: explicitCookie}
		clientMu.Lock()
		defer clientMu.Unlock()
		if c, ok := clients[key]; ok {
			return c, nil
		}
		c, err := newTLSClient(follow, explicitCookie)
		if err != nil {
			return nil, err
		}
		clients[key] = c
		return c, nil
	}

	// Install fetch(input, init)
	_ = vm.Set("fetch", func(call goja.FunctionCall) goja.Value {
		p, resolve, reject := vm.NewPromise()

		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
			_ = reject(vm.NewTypeError("fetch requires a URL"))
			return vm.ToValue(p)
		}

		targetURL := ""
		arg0 := call.Arguments[0]
		if obj, ok := arg0.(*goja.Object); ok {
			if uVal := obj.Get("url"); uVal != nil && !goja.IsUndefined(uVal) {
				targetURL = uVal.String()
			} else {
				targetURL = arg0.String()
			}
		} else {
			targetURL = arg0.String()
		}

		method := "GET"
		var bodyBytes []byte
		hasBody := false
		followRedirects := true
		redirectMode := "follow"
		userHeaders := make(map[string]string)
		hasExplicitCookie := false

		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) && !goja.IsNull(call.Arguments[1]) {
			initObj := call.Arguments[1].ToObject(vm)
			if mVal := initObj.Get("method"); mVal != nil && !goja.IsUndefined(mVal) && !goja.IsNull(mVal) {
				if m := strings.ToUpper(strings.TrimSpace(mVal.String())); m != "" {
					method = m
				}
			}
			if rVal := initObj.Get("redirect"); rVal != nil && !goja.IsUndefined(rVal) && !goja.IsNull(rVal) {
				redirectMode = strings.ToLower(strings.TrimSpace(rVal.String()))
				if redirectMode == "manual" || redirectMode == "error" {
					followRedirects = false
				}
			}
			if bVal := initObj.Get("body"); bVal != nil && !goja.IsUndefined(bVal) && !goja.IsNull(bVal) {
				bodyBytes = extractJSBodyBytes(vm, bVal)
				hasBody = true
			}
			if hVal := initObj.Get("headers"); hVal != nil && !goja.IsUndefined(hVal) && !goja.IsNull(hVal) {
				parsedHeaders := extractJSHeaders(vm, hVal)
				for k, v := range parsedHeaders {
					userHeaders[k] = v
					if strings.EqualFold(k, "cookie") {
						hasExplicitCookie = true
					}
				}
			}
		}

		loop.addPending(1)
		go func() {
			var (
				respStatus     int
				respStatusText string
				respHeaders    http.Header
				respBody       []byte
				finalURL       string
				redirected     bool
				reqErr         error
			)

			func() {
				var bodyReader io.Reader
				if hasBody && method != http.MethodGet && method != http.MethodHead {
					bodyReader = bytes.NewReader(bodyBytes)
				}

				if ocrURL != "" && isSameOriginURL(targetURL, ocrURL) {
					req, err := stdhttp.NewRequestWithContext(runCtx, method, targetURL, bodyReader)
					if err != nil {
						reqErr = fmt.Errorf("build request error: %w", err)
						return
					}
					for k, v := range userHeaders {
						req.Header.Set(k, v)
					}
					directClient := &stdhttp.Client{Timeout: time.Duration(timeout) * time.Second}
					resp, err := directClient.Do(req)
					if err != nil {
						reqErr = err
						return
					}
					defer resp.Body.Close()
					data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSFetchBodyBytes))
					if err != nil {
						reqErr = err
						return
					}
					respStatus = resp.StatusCode
					respStatusText = resp.Status
					if idx := strings.IndexByte(respStatusText, ' '); idx > 0 {
						respStatusText = respStatusText[idx+1:]
					}
					fHdrs := make(http.Header, len(resp.Header))
					for k, vals := range resp.Header {
						fHdrs[k] = append([]string(nil), vals...)
					}
					respHeaders = fHdrs
					respBody = data
					finalURL = targetURL
					return
				}

				client, err := getClient(followRedirects, hasExplicitCookie)
				if err != nil {
					reqErr = fmt.Errorf("tls client init error: %w", err)
					return
				}

				req, err := http.NewRequestWithContext(runCtx, method, targetURL, bodyReader)
				if err != nil {
					reqErr = fmt.Errorf("build request error: %w", err)
					return
				}

				if err := cm.ensureLoaded(runCtx, targetURL); err != nil {
					reqErr = fmt.Errorf("cookie error: %w", err)
					return
				}
				if !hasExplicitCookie {
					cm.recordMatchedForURL(targetURL)
					if used := len(jar.Cookies(req.URL)); used > 0 {
						stateMu.Lock()
						cookiesUsed += used
						stateMu.Unlock()
					}
				}
				recordJarURL(req.URL)

				applyFetchBrowserHeaders(req, preset, profile, targetURL, "", userHeaders)

				var reqHeaderSnap http.Header
				if debugEnabled {
					reqCopy := *req
					reqCopy.Header = req.Header.Clone()
					if !hasExplicitCookie {
						for _, c := range jar.Cookies(req.URL) {
							reqCopy.AddCookie(c)
						}
					}
					reqHeaderSnap = reqCopy.Header
				}

				resp, err := client.Do(req)
				if err != nil {
					if debugEnabled {
						reqCopy := *req
						reqCopy.Header = reqHeaderSnap
						appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, 0, fmt.Sprintf("error: %v", err), nil, nil, false))
					}
					reqErr = err
					return
				}
				defer resp.Body.Close()

				if redirectMode == "error" && resp.StatusCode >= 300 && resp.StatusCode <= 399 {
					if debugEnabled {
						reqCopy := *req
						reqCopy.Header = reqHeaderSnap
						appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, nil, false))
					}
					reqErr = fmt.Errorf("unexpected redirect (%d) with redirect: 'error'", resp.StatusCode)
					return
				}

				data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSFetchBodyBytes))
				if err != nil {
					if debugEnabled {
						reqCopy := *req
						reqCopy.Header = reqHeaderSnap
						appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, nil, false))
					}
					reqErr = err
					return
				}
				if debugEnabled {
					reqCopy := *req
					reqCopy.Header = reqHeaderSnap
					appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, data, len(data) > maxDebugBodyBytes))
				}
				respStatus = resp.StatusCode
				respStatusText = resp.Status
				if idx := strings.IndexByte(respStatusText, ' '); idx > 0 {
					respStatusText = respStatusText[idx+1:]
				}
				respHeaders = resp.Header
				respBody = data
				if resp.Request != nil && resp.Request.URL != nil {
					finalURL = resp.Request.URL.String()
					redirected = finalURL != targetURL
					recordJarURL(resp.Request.URL)
				} else {
					finalURL = targetURL
				}

				stateMu.Lock()
				lastStatus = respStatus
				stateMu.Unlock()
			}()

			loop.enqueue(func() {
				defer loop.addPending(-1)
				if reqErr != nil {
					_ = reject(vm.NewGoError(reqErr))
					return
				}
				respObj := buildJSResponse(vm, respStatus, respStatusText, finalURL, redirected, respHeaders, respBody)
				_ = resolve(respObj)
			})
		}()

		return vm.ToValue(p)
	})

	finish := func(res jsRunResult) jsRunResult {
		if cm.isCloudCookie && cm.cookieSourceSlot == -1 && cm.payload != nil && cm.payload.Slot > 0 {
			rotate := !res.Success
			_ = r.store.SetTaskCloudCookieSlotState(task.ID, cm.cookieSourceID, cm.payload.Slot, rotate)
			if rotate && task.CacheCookie {
				_ = r.store.MarkTaskCookieCacheStale(task.ID)
			}
		}
		return res
	}

	// Execute the script (wrapped in an async IIFE to allow top-level await & return)
	val, err := vm.RunString(wrapAsyncJSScript(task.Script))
	if err != nil {
		return finish(jsRunResult{
			Success:     false,
			HTTPStatus:  lastStatus,
			CookiesUsed: cookiesUsed,
			Message:     "JS error: " + err.Error(),
			Snippet:     truncateSnippet(consoleBuf.String(), 1000),
			DebugLog:    debugBuf.String(),
		})
	}

	// If the script returned a Promise, drive the event loop until it settles.
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		if p, ok := val.Export().(*goja.Promise); ok {
			for p.State() == goja.PromiseStatePending {
				// First drain any already-queued callbacks.
				for _, fn := range loop.drain() {
					fn()
				}
				if p.State() != goja.PromiseStatePending {
					break
				}
				if loop.pendingCount() == 0 {
					return finish(jsRunResult{
						Success:     false,
						HTTPStatus:  lastStatus,
						CookiesUsed: cookiesUsed,
						Message:     "JS promise remained pending with no active async operations",
						Snippet:     truncateSnippet(consoleBuf.String(), 1000),
						DebugLog:    debugBuf.String(),
					})
				}
				select {
				case <-runCtx.Done():
					return finish(jsRunResult{
						Success:     false,
						HTTPStatus:  lastStatus,
						CookiesUsed: cookiesUsed,
						Message:     fmt.Sprintf("JS timeout/canceled: %v", runCtx.Err()),
						Snippet:     truncateSnippet(consoleBuf.String(), 1000),
						DebugLog:    debugBuf.String(),
					})
				case <-loop.notify:
					for _, fn := range loop.drain() {
						fn()
					}
				}
			}

			if p.State() == goja.PromiseStateRejected {
				if task.CacheCookie && cm.isCloudCookie && lastStatus > 0 && runCtx.Err() == nil {
					_ = r.store.MarkTaskCookieCacheStale(task.ID)
				}
				return finish(jsRunResult{
					Success:     false,
					HTTPStatus:  lastStatus,
					CookiesUsed: cookiesUsed,
					Message:     "JS promise rejected: " + formatGojaValue(vm, p.Result()),
					Snippet:     truncateSnippet(consoleBuf.String(), 1000),
					DebugLog:    debugBuf.String(),
				})
			}
			val = p.Result()
		}
	}

	ret := evalJSReturnValue(val)
	if len(ret.UpdateEnv) > 0 && task.ID > 0 {
		if err := r.store.MergeTaskEnv(task.ID, ret.UpdateEnv); err != nil {
			ret.Message = fmt.Sprintf("%s (update_env error: %v)", ret.Message, err)
		}
	}
	if ret.ClearCookies && task.ID > 0 {
		_ = r.store.ClearTaskCookieCache(task.ID)
	} else if ret.UpdateCookies && task.ID > 0 {
		_ = cm.ensureLoaded(runCtx, "")
		if cm.selfCached && cm.payload != nil {
			for _, list := range cm.payload.Cookies {
				for _, c := range list {
					host := cloudcookie.NormalizeDomain(c.Domain)
					if host == "" {
						continue
					}
					scheme := "http"
					if c.Secure {
						scheme = "https"
					}
					p := c.Path
					if p == "" {
						p = "/"
					}
					recordJarURL(&url.URL{Scheme: scheme, Host: host, Path: p})
				}
			}
		}
		stateMu.Lock()
		urlsSnap := append([]*url.URL(nil), jarURLs...)
		stateMu.Unlock()
		payload := buildJarCookiePayload(jar, urlsSnap)
		if b, err := json.Marshal(payload); err == nil {
			_ = r.store.SetTaskCookieCache(task.ID, selfManagedCookieSourceID, string(b))
		}
	} else if ret.Success {
		if task.CacheCookie && cm.isCloudCookie && !cm.fromCache && cm.payload != nil {
			r.saveTaskCookieCache(task.ID, cm.cookieSourceID, cm.payload, cm.collectedCookies())
		}
	} else if task.CacheCookie && cm.isCloudCookie && lastStatus > 0 && runCtx.Err() == nil {
		_ = r.store.MarkTaskCookieCacheStale(task.ID)
	}
	snippet := truncateSnippet(consoleBuf.String(), 1000)
	if snippet == "" && lastStatus > 0 {
		snippet = fmt.Sprintf("last HTTP status: %d", lastStatus)
	}
	return finish(jsRunResult{
		Success:     ret.Success,
		HTTPStatus:  lastStatus,
		CookiesUsed: cookiesUsed,
		Message:     ret.Message,
		Snippet:     snippet,
		DebugLog:    debugBuf.String(),
	})
}

// wrapAsyncJSScript wraps a user JS task script in an async IIFE bound to globalThis
// so top-level await and top-level return work naturally without shifting line numbers.
// If the last statement is an ExpressionStatement, it is rewritten to return (...)
// to preserve completion-value semantics for existing scripts.
func wrapAsyncJSScript(script string) string {
	if strings.TrimSpace(script) == "" {
		return script
	}
	// Keep the opening prefix on line 1 (no trailing newline) to preserve 1:1 line numbers.
	// Put a newline before the closing suffix so trailing `//` comments do not comment it out.
	const prefix = "(async function() {"
	wrapped := prefix + script + "\n}).call(globalThis)"
	prog, err := parser.ParseFile(nil, "", wrapped, 0)
	if err != nil || len(prog.Body) != 1 {
		return script
	}
	topStmt, ok := prog.Body[0].(*ast.ExpressionStatement)
	if !ok {
		return script
	}
	callExpr, ok := topStmt.Expression.(*ast.CallExpression)
	if !ok {
		return script
	}
	dotExpr, ok := callExpr.Callee.(*ast.DotExpression)
	if !ok {
		return script
	}
	fnLit, ok := dotExpr.Left.(*ast.FunctionLiteral)
	if !ok || fnLit.Body == nil || len(fnLit.Body.List) == 0 {
		return wrapped
	}
	lastIdx := len(fnLit.Body.List) - 1
	lastStmt := fnLit.Body.List[lastIdx]
	exprStmt, ok := lastStmt.(*ast.ExpressionStatement)
	if !ok || exprStmt.Expression == nil {
		return wrapped
	}
	startBound := len(prefix)
	if lastIdx > 0 {
		startBound = int(fnLit.Body.List[lastIdx-1].Idx1()) - 1
	}
	exprStart := int(exprStmt.Idx0()) - 1
	if startBound < 0 || exprStart < startBound || exprStart > len(wrapped) {
		return wrapped
	}
	pos := skipTriviaAndSemicolons(wrapped, startBound, exprStart)
	return wrapped[:pos] + "return " + wrapped[pos:]
}

func skipTriviaAndSemicolons(s string, start, limit int) int {
	i := start
	for i < limit {
		switch s[i] {
		case ' ', '\t', '\r', '\n', ';':
			i++
		case '/':
			if i+1 < limit && s[i+1] == '/' {
				i += 2
				for i < limit && s[i] != '\n' {
					i++
				}
			} else if i+1 < limit && s[i+1] == '*' {
				i += 2
				for i+1 < limit && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < limit {
					i += 2
				} else {
					return limit
				}
			} else {
				return i
			}
		default:
			return i
		}
	}
	return i
}

type jsReturnEval struct {
	Success       bool
	Message       string
	UpdateEnv     map[string]string
	UpdateCookies bool
	ClearCookies  bool
}

func evalJSReturnValue(val goja.Value) jsReturnEval {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return jsReturnEval{Success: true, Message: "JS completed"}
	}
	if obj, ok := val.(*goja.Object); ok && obj.ClassName() == "Object" {
		res := jsReturnEval{Success: true, Message: "JS completed"}
		if exitVal := obj.Get("exit_status"); exitVal != nil && !goja.IsUndefined(exitVal) && !goja.IsNull(exitVal) {
			res.Success, res.Message = evalJSExitCode(exitVal)
		}
		if envVal := obj.Get("update_env"); envVal != nil && !goja.IsUndefined(envVal) && !goja.IsNull(envVal) {
			if envObj, ok := envVal.(*goja.Object); ok {
				keys := envObj.Keys()
				if len(keys) > 0 {
					res.UpdateEnv = make(map[string]string, len(keys))
					for _, k := range keys {
						v := envObj.Get(k)
						if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
							continue
						}
						res.UpdateEnv[k] = v.String()
					}
				}
			}
		}
		if cookieVal := obj.Get("update_cookies"); cookieVal != nil && !goja.IsUndefined(cookieVal) && !goja.IsNull(cookieVal) {
			res.UpdateCookies = cookieVal.ToBoolean()
		}
		if clearVal := obj.Get("clear_cookies"); clearVal != nil && !goja.IsUndefined(clearVal) && !goja.IsNull(clearVal) {
			res.ClearCookies = clearVal.ToBoolean()
		}
		return res
	}
	ok, msg := evalJSExitCode(val)
	if !ok || strings.HasPrefix(msg, "JS exited with") {
		return jsReturnEval{Success: ok, Message: msg}
	}
	return jsReturnEval{Success: true, Message: "JS completed"}
}

func evalJSExitCode(val goja.Value) (bool, string) {
	switch v := val.Export().(type) {
	case int64:
		if v == 0 {
			return true, "JS exited with 0"
		}
		return false, fmt.Sprintf("JS exited with non-zero code %d", v)
	case int:
		if v == 0 {
			return true, "JS exited with 0"
		}
		return false, fmt.Sprintf("JS exited with non-zero code %d", v)
	case float64:
		if math.IsNaN(v) || v != 0 {
			return false, fmt.Sprintf("JS exited with non-zero code %v", v)
		}
		return true, "JS exited with 0"
	default:
		return true, "JS completed"
	}
}

func buildJarCookiePayload(jar http.CookieJar, urls []*url.URL) *cloudcookie.SlotDataPayload {
	payload := &cloudcookie.SlotDataPayload{
		Cookies: make(map[string][]cloudcookie.SerializedCookie),
	}
	type cookieKey struct {
		domain string
		name   string
	}
	seen := make(map[cookieKey]struct{})
	count := 0
	for _, u := range urls {
		if u == nil {
			continue
		}
		host := cloudcookie.NormalizeDomain(u.Hostname())
		if host == "" {
			continue
		}
		for _, c := range jar.Cookies(u) {
			if c.Name == "" {
				continue
			}
			k := cookieKey{domain: host, name: c.Name}
			if _, exists := seen[k]; exists {
				continue
			}
			seen[k] = struct{}{}
			payload.Cookies[host] = append(payload.Cookies[host], cloudcookie.SerializedCookie{
				Name:    c.Name,
				Value:   c.Value,
				Domain:  host,
				Path:    "/",
				Session: true,
			})
			count++
		}
	}
	payload.CookieCount = count
	payload.DomainCount = len(payload.Cookies)
	return payload
}

func formatGojaValue(vm *goja.Runtime, v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if obj, ok := v.(*goja.Object); ok {
		if msg := obj.Get("message"); msg != nil && !goja.IsUndefined(msg) {
			if name := obj.Get("name"); name != nil && !goja.IsUndefined(name) {
				return name.String() + ": " + msg.String()
			}
			return msg.String()
		}
		if b, err := json.Marshal(v.Export()); err == nil {
			return string(b)
		}
	}
	return v.String()
}

func extractJSHeaders(vm *goja.Runtime, val goja.Value) map[string]string {
	out := make(map[string]string)
	obj := val.ToObject(vm)
	// Support Headers-like object with entries() or _map
	if rawMap := obj.Get("_map"); rawMap != nil && !goja.IsUndefined(rawMap) && !goja.IsNull(rawMap) {
		obj = rawMap.ToObject(vm)
	}
	for _, k := range obj.Keys() {
		v := obj.Get(k)
		if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			out[k] = v.String()
		}
	}
	return out
}

func applyFetchBrowserHeaders(
	req *http.Request,
	preset tlsPreset,
	profile store.Profile,
	targetURL string,
	cookieHeader string,
	userHeaders map[string]string,
) {
	ua := strings.TrimSpace(profile.UserAgent)
	if ua == "" {
		ua = preset.Info.DefaultUA
	}
	acceptLang := strings.TrimSpace(profile.AcceptLanguage)
	if acceptLang == "" {
		acceptLang = "en-US,en;q=0.9"
	}

	major := preset.Info.ChromeMajor
	secCHUA := fmt.Sprintf(`"Chromium";v="%s", "Google Chrome";v="%s", "Not-A.Brand";v="99"`, major, major)

	req.Header.Set("sec-ch-ua", secCHUA)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("user-agent", ua)
	req.Header.Set("accept", "*/*")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("accept-language", acceptLang)

	if parsed, err := url.Parse(targetURL); err == nil && parsed.Host != "" {
		req.Header.Set("host", parsed.Host)
	}
	if cookieHeader != "" {
		req.Header.Set("cookie", cookieHeader)
	}

	for k, v := range profile.CustomHeaders {
		if cleanKey := sanitizeHTTPHeaderText(k); cleanKey != "" {
			req.Header.Set(cleanKey, sanitizeHTTPHeaderText(v))
		}
	}
	for k, v := range userHeaders {
		if cleanKey := sanitizeHTTPHeaderText(k); cleanKey != "" {
			req.Header.Set(cleanKey, sanitizeHTTPHeaderText(v))
		}
	}

	req.Header[http.HeaderOrderKey] = []string{
		"host",
		"connection",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"user-agent",
		"accept",
		"sec-fetch-site",
		"sec-fetch-mode",
		"sec-fetch-dest",
		"accept-encoding",
		"accept-language",
		"cookie",
	}
}

func buildJSResponse(
	vm *goja.Runtime,
	status int,
	statusText string,
	finalURL string,
	redirected bool,
	hdrs http.Header,
	body []byte,
) goja.Value {
	respObj := vm.NewObject()
	_ = respObj.Set("status", status)
	_ = respObj.Set("statusText", statusText)
	_ = respObj.Set("ok", status >= 200 && status <= 299)
	_ = respObj.Set("url", finalURL)
	_ = respObj.Set("redirected", redirected)
	_ = respObj.Set("bodyUsed", false)

	// Build Headers instance via JS constructor
	headersCtor, ok := goja.AssertConstructor(vm.Get("Headers"))
	initMap := vm.NewObject()
	for k, vals := range hdrs {
		_ = initMap.Set(strings.ToLower(k), strings.Join(vals, ", "))
	}
	if ok {
		if headersInst, err := headersCtor(nil, initMap); err == nil {
			_ = respObj.Set("headers", headersInst)
		} else {
			_ = respObj.Set("headers", initMap)
		}
	} else {
		_ = respObj.Set("headers", initMap)
	}

	_ = respObj.Set("text", func(call goja.FunctionCall) goja.Value {
		_ = respObj.Set("bodyUsed", true)
		p, resolve, _ := vm.NewPromise()
		_ = resolve(vm.ToValue(string(body)))
		return vm.ToValue(p)
	})
	_ = respObj.Set("json", func(call goja.FunctionCall) goja.Value {
		_ = respObj.Set("bodyUsed", true)
		p, resolve, reject := vm.NewPromise()
		var parsed any
		if err := json.Unmarshal(body, &parsed); err != nil {
			_ = reject(vm.NewGoError(err))
		} else {
			_ = resolve(vm.ToValue(parsed))
		}
		return vm.ToValue(p)
	})
	_ = respObj.Set("arrayBuffer", func(call goja.FunctionCall) goja.Value {
		_ = respObj.Set("bodyUsed", true)
		p, resolve, _ := vm.NewPromise()
		ab := vm.NewArrayBuffer(body)
		_ = resolve(vm.ToValue(ab))
		return vm.ToValue(p)
	})
	_ = respObj.Set("clone", func(call goja.FunctionCall) goja.Value {
		return buildJSResponse(vm, status, statusText, finalURL, redirected, hdrs, body)
	})

	return respObj
}

func installWebGlobals(vm *goja.Runtime) {
	installCryptoGlobals(vm)
	installEncodingGlobals(vm)
	// URLSearchParams & Headers in lightweight JS
	_, _ = vm.RunString(`
		class Headers {
			constructor(init) {
				this._map = {};
				if (init instanceof Headers) {
					for (const k of Object.keys(init._map)) {
						this._map[k] = init._map[k];
					}
				} else if (Array.isArray(init)) {
					for (const pair of init) {
						if (Array.isArray(pair) && pair.length >= 2) {
							this.append(pair[0], pair[1]);
						}
					}
				} else if (init && typeof init === 'object') {
					for (const k of Object.keys(init)) {
						this.set(k, init[k]);
					}
				}
			}
			_norm(name) { return String(name).toLowerCase(); }
			get(name) {
				const k = this._norm(name);
				return Object.prototype.hasOwnProperty.call(this._map, k) ? this._map[k] : null;
			}
			has(name) { return Object.prototype.hasOwnProperty.call(this._map, this._norm(name)); }
			set(name, value) { this._map[this._norm(name)] = String(value); }
			append(name, value) {
				const k = this._norm(name);
				this._map[k] = Object.prototype.hasOwnProperty.call(this._map, k)
					? this._map[k] + ', ' + String(value)
					: String(value);
			}
			delete(name) { delete this._map[this._norm(name)]; }
			keys() { return Object.keys(this._map); }
			values() { return Object.values(this._map); }
			entries() { return Object.entries(this._map); }
			forEach(cb, thisArg) {
				for (const [k, v] of Object.entries(this._map)) {
					cb.call(thisArg, v, k, this);
				}
			}
		}

		class URLSearchParams {
			constructor(init) {
				this._pairs = [];
				if (typeof init === 'string') {
					const s = init.startsWith('?') ? init.slice(1) : init;
					if (s) {
						for (const part of s.split('&')) {
							const idx = part.indexOf('=');
							if (idx >= 0) {
								this._pairs.push([
									decodeURIComponent(part.slice(0, idx).replace(/\+/g, ' ')),
									decodeURIComponent(part.slice(idx + 1).replace(/\+/g, ' '))
								]);
							} else {
								this._pairs.push([decodeURIComponent(part.replace(/\+/g, ' ')), '']);
							}
						}
					}
				} else if (init && typeof init === 'object') {
					for (const [k, v] of Object.entries(init)) {
						this._pairs.push([String(k), String(v)]);
					}
				}
			}
			append(k, v) { this._pairs.push([String(k), String(v)]); }
			set(k, v) {
				const key = String(k);
				this.delete(key);
				this._pairs.push([key, String(v)]);
			}
			get(k) {
				const found = this._pairs.find(([key]) => key === String(k));
				return found ? found[1] : null;
			}
			getAll(k) { return this._pairs.filter(([key]) => key === String(k)).map(([, v]) => v); }
			has(k) { return this._pairs.some(([key]) => key === String(k)); }
			delete(k) { this._pairs = this._pairs.filter(([key]) => key !== String(k)); }
			toString() {
				return this._pairs
					.map(([k, v]) => encodeURIComponent(k) + '=' + encodeURIComponent(v))
					.join('&');
			}
		}
	`)

	// Go-backed URL constructor
	_ = vm.Set("URL", func(call goja.ConstructorCall) *goja.Object {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("URL requires at least 1 argument"))
		}
		raw := call.Arguments[0].String()
		parsed, err := url.Parse(raw)
		if err != nil {
			panic(vm.NewTypeError("Invalid URL: %s", err.Error()))
		}
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) {
			base, err := url.Parse(call.Arguments[1].String())
			if err != nil {
				panic(vm.NewTypeError("Invalid base URL: %s", err.Error()))
			}
			parsed = base.ResolveReference(parsed)
		}
		obj := call.This
		_ = obj.Set("href", parsed.String())
		_ = obj.Set("protocol", parsed.Scheme+":")
		_ = obj.Set("host", parsed.Host)
		_ = obj.Set("hostname", parsed.Hostname())
		_ = obj.Set("port", parsed.Port())
		_ = obj.Set("pathname", parsed.EscapedPath())
		search := ""
		if parsed.RawQuery != "" {
			search = "?" + parsed.RawQuery
		}
		_ = obj.Set("search", search)
		hash := ""
		if parsed.Fragment != "" {
			hash = "#" + parsed.Fragment
		}
		_ = obj.Set("hash", hash)
		_ = obj.Set("origin", parsed.Scheme+"://"+parsed.Host)
		uspCtor, _ := goja.AssertConstructor(vm.Get("URLSearchParams"))
		if uspCtor != nil {
			if usp, err := uspCtor(nil, vm.ToValue(search)); err == nil {
				_ = obj.Set("searchParams", usp)
			}
		}
		_ = obj.Set("toString", func(goja.FunctionCall) goja.Value {
			return vm.ToValue(parsed.String())
		})
		return nil
	})
}

func isSameOriginURL(a, b string) bool {
	ua, err := url.Parse(a)
	if err != nil || ua.Scheme == "" || ua.Host == "" {
		return false
	}
	ub, err := url.Parse(b)
	if err != nil || ub.Scheme == "" || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func extractJSBodyBytes(vm *goja.Runtime, v goja.Value) []byte {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	if ab, ok := v.Export().(goja.ArrayBuffer); ok {
		b := ab.Bytes()
		out := make([]byte, len(b))
		copy(out, b)
		return out
	}
	if bs, ok := v.Export().([]byte); ok {
		out := make([]byte, len(bs))
		copy(out, bs)
		return out
	}
	if obj, ok := v.(*goja.Object); ok {
		bufVal := obj.Get("buffer")
		if bufVal != nil && !goja.IsUndefined(bufVal) && !goja.IsNull(bufVal) {
			if ab, ok := bufVal.Export().(goja.ArrayBuffer); ok {
				raw := ab.Bytes()
				offset := 0
				length := len(raw)
				if offVal := obj.Get("byteOffset"); offVal != nil && !goja.IsUndefined(offVal) {
					offset = int(offVal.ToInteger())
				}
				if lenVal := obj.Get("byteLength"); lenVal != nil && !goja.IsUndefined(lenVal) {
					length = int(lenVal.ToInteger())
				}
				if offset >= 0 && length >= 0 && offset+length <= len(raw) {
					out := make([]byte, length)
					copy(out, raw[offset:offset+length])
					return out
				}
			}
		}
	}
	return []byte(v.String())
}

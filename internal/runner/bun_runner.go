package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

var builtinJSModules = map[string]struct{}{
	"assert": {}, "async_hooks": {}, "buffer": {}, "bun": {}, "child_process": {},
	"cluster": {}, "console": {}, "constants": {}, "crypto": {}, "dgram": {},
	"diagnostics_channel": {}, "dns": {}, "domain": {}, "events": {}, "fs": {},
	"http": {}, "http2": {}, "https": {}, "inspector": {}, "module": {}, "net": {},
	"os": {}, "path": {}, "perf_hooks": {}, "process": {}, "punycode": {},
	"querystring": {}, "readline": {}, "repl": {}, "stream": {}, "string_decoder": {},
	"sys": {}, "timers": {}, "tls": {}, "trace_events": {}, "tty": {}, "url": {},
	"util": {}, "v8": {}, "vm": {}, "wasi": {}, "worker_threads": {}, "zlib": {},
}

func (r *Runner) runBunJSTask(ctx context.Context, task store.Task, profile store.Profile, envVars map[string]string, debugEnabled bool) jsRunResult {
	timeout := task.TimeoutSeconds
	if timeout <= 0 {
		timeout = 30
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	cfg, err := r.store.GetSettings()
	if err != nil {
		return jsRunResult{
			Success: false,
			Message: fmt.Sprintf("load settings: %v", err),
		}
	}
	dataDir := r.DataDir()
	var bunBin string
	if strings.TrimSpace(cfg.BunPath) == "" {
		if detected := r.DetectedBunPath(); detected != "" {
			bunBin, err = ResolveBunBinary(detected, dataDir)
		}
	}
	if bunBin == "" {
		bunBin, err = ResolveBunBinary(cfg.BunPath, dataDir)
	}
	if err != nil {
		return jsRunResult{
			Success: false,
			Message: err.Error(),
		}
	}

	// Prepare workspace directories
	baseDir := dataDir
	if strings.TrimSpace(baseDir) == "" {
		baseDir = os.TempDir()
	}
	var taskDir string
	cleanupTaskDir := false
	if task.ID > 0 {
		taskDir = filepath.Join(baseDir, "tasks", fmt.Sprintf("%d", task.ID))
	} else {
		tmp, err := os.MkdirTemp("", "qdgo-bun-task-*")
		if err != nil {
			return jsRunResult{Success: false, Message: fmt.Sprintf("create temp task dir: %v", err)}
		}
		taskDir = tmp
		cleanupTaskDir = true
	}
	if cleanupTaskDir {
		defer func() { _ = os.RemoveAll(taskDir) }()
	}
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("create task dir %s: %v", taskDir, err)}
	}

	depsDir := taskDir
	if task.TemplateID != nil && *task.TemplateID > 0 {
		depsDir = filepath.Join(baseDir, "templates", fmt.Sprintf("%d", *task.TemplateID))
		if err := os.MkdirAll(depsDir, 0o755); err != nil {
			return jsRunResult{Success: false, Message: fmt.Sprintf("create template deps dir %s: %v", depsDir, err)}
		}
	}

	// Detect & install npm dependencies if needed
	deps := extractJSDependencies(task.Script)
	if err := ensureBunDependencies(runCtx, bunBin, baseDir, depsDir, deps); err != nil {
		return jsRunResult{
			Success: false,
			Message: fmt.Sprintf("install dependencies error: %v", err),
		}
	}
	if depsDir != taskDir && len(deps) > 0 {
		if err := ensureNodeModulesSymlink(depsDir, taskDir); err != nil {
			return jsRunResult{
				Success: false,
				Message: fmt.Sprintf("link template node_modules: %v", err),
			}
		}
	}

	// Write wrapped user script + runner entrypoint, then bundle to task.js
	userEntryPath := filepath.Join(taskDir, "_qdgo_user.mjs")
	if err := os.WriteFile(userEntryPath, []byte(wrapBunUserScript(task.Script)), 0o600); err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("write user script: %v", err)}
	}
	runnerEntryPath := filepath.Join(taskDir, "_qdgo_runner.mjs")
	if err := os.WriteFile(runnerEntryPath, []byte(bunRunnerEntryScript), 0o600); err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("write runner script: %v", err)}
	}

	bundledPath := filepath.Join(taskDir, "task.js")
	buildCmd := exec.CommandContext(runCtx, bunBin, "build", "_qdgo_runner.mjs", "--outfile", "task.js", "--target", "bun")
	buildCmd.Dir = taskDir
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		return jsRunResult{
			Success: false,
			Message: fmt.Sprintf("bun build failed: %v", err),
			Snippet: truncateSnippet(strings.TrimSpace(string(buildOut)), 1000),
		}
	}
	_ = bundledPath

	// Prepare TLS client, cookie jar, cookie matcher, and optional Virtual CDP Proxy
	preset := lookupTLSPreset(profile.TLSProfile)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("cookie jar init error: %v", err)}
	}
	cm := newCookieMatcher(r, task, profile, jar)

	effectiveCDPURL := strings.TrimSpace(cfg.BrowserCDPURL)
	var cdpProxy *virtualCDPProxy
	if effectiveCDPURL != "" {
		initialLS := parseLocalStorageEnv(envVars[localStorageEnvKey])
		cdpProxy, err = startVirtualCDPProxy(runCtx, effectiveCDPURL, profile, cm, initialLS)
		if err != nil {
			return jsRunResult{Success: false, Message: fmt.Sprintf("start virtual CDP proxy: %v", err)}
		}
		defer cdpProxy.Close()
		effectiveCDPURL = cdpProxy.BaseURL()
	}

	ocrSrv, err := startLocalOCRServer(runCtx, r.store.GetSettings)
	if err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("start OCR server: %v", err)}
	}
	defer ocrSrv.Close()

	// Write .env file in taskDir
	dotEnvContent := buildBunDotEnv(envVars, effectiveCDPURL, ocrSrv.URL(), task, profile)
	dotEnvPath := filepath.Join(taskDir, ".env")
	if err := os.WriteFile(dotEnvPath, []byte(dotEnvContent), 0o600); err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("write .env: %v", err)}
	}

	var (
		stateMu     sync.Mutex
		debugBuf    strings.Builder
		lastStatus  int
		cookiesUsed int
		jarURLs     []*url.URL
		jarURLSeen  = make(map[string]struct{})
		hasResult   bool
		resultValue any
		clients     = make(map[bunClientKey]tls_client.HttpClient)
		clientMu    sync.Mutex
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

	getClient := func(follow bool, explicitCookie bool) (tls_client.HttpClient, error) {
		key := bunClientKey{follow: follow, explicitCookie: explicitCookie}
		clientMu.Lock()
		defer clientMu.Unlock()
		if c, ok := clients[key]; ok {
			return c, nil
		}
		var clientJar fhttp.CookieJar = jar
		if explicitCookie {
			clientJar = &writeOnlyCookieJar{jar: jar}
		}
		opts := []tls_client.HttpClientOption{
			tls_client.WithTimeoutSeconds(timeout),
			tls_client.WithClientProfile(preset.Profile),
			tls_client.WithCookieJar(clientJar),
		}
		if !follow {
			opts = append(opts, tls_client.WithNotFollowRedirects())
		}
		if strings.TrimSpace(profile.ProxyURL) != "" {
			opts = append(opts, tls_client.WithProxyUrl(strings.TrimSpace(profile.ProxyURL)))
		}
		c, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
		if err != nil {
			return nil, err
		}
		clients[key] = c
		return c, nil
	}

	bridgeToken, err := randomHexToken(24)
	if err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("generate bridge token: %v", err)}
	}

	bridgeMux := http.NewServeMux()
	bridgeMux.HandleFunc("POST /fetch", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Qdgo-Bridge-Token") != bridgeToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var payload struct {
			URL        string            `json:"url"`
			Method     string            `json:"method"`
			Headers    map[string]string `json:"headers"`
			BodyBase64 string            `json:"body_base64"`
			HasBody    bool              `json:"has_body"`
			Redirect   string            `json:"redirect"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, maxJSFetchBodyBytes+1024*1024)).Decode(&payload); err != nil {
			writeBridgeError(w, http.StatusBadRequest, err.Error())
			return
		}
		targetURL := strings.TrimSpace(payload.URL)
		if targetURL == "" {
			writeBridgeError(w, http.StatusBadRequest, "fetch requires a URL")
			return
		}
		method := strings.ToUpper(strings.TrimSpace(payload.Method))
		if method == "" {
			method = http.MethodGet
		}
		redirectMode := strings.ToLower(strings.TrimSpace(payload.Redirect))
		followRedirects := redirectMode != "manual" && redirectMode != "error"

		userHeaders := make(map[string]string, len(payload.Headers))
		hasExplicitCookie := false
		for k, v := range payload.Headers {
			userHeaders[k] = v
			if strings.EqualFold(k, "cookie") {
				hasExplicitCookie = true
			}
		}

		client, err := getClient(followRedirects, hasExplicitCookie)
		if err != nil {
			writeBridgeError(w, http.StatusBadGateway, fmt.Sprintf("tls client init error: %v", err))
			return
		}

		var bodyReader io.Reader
		if payload.HasBody && method != fhttp.MethodGet && method != fhttp.MethodHead {
			rawBody, err := base64.StdEncoding.DecodeString(payload.BodyBase64)
			if err != nil {
				writeBridgeError(w, http.StatusBadRequest, fmt.Sprintf("decode request body: %v", err))
				return
			}
			bodyReader = bytes.NewReader(rawBody)
		}

		freq, err := fhttp.NewRequestWithContext(runCtx, method, targetURL, bodyReader)
		if err != nil {
			writeBridgeError(w, http.StatusBadRequest, fmt.Sprintf("build request error: %v", err))
			return
		}

		if err := cm.ensureLoaded(runCtx, targetURL); err != nil {
			writeBridgeError(w, http.StatusBadGateway, fmt.Sprintf("cookie error: %v", err))
			return
		}
		if !hasExplicitCookie {
			cm.recordMatchedForURL(targetURL)
			if used := len(jar.Cookies(freq.URL)); used > 0 {
				stateMu.Lock()
				cookiesUsed += used
				stateMu.Unlock()
			}
		}
		recordJarURL(freq.URL)

		applyFetchBrowserHeaders(freq, preset, profile, targetURL, "", userHeaders)

		var reqHeaderSnap fhttp.Header
		if debugEnabled {
			reqCopy := *freq
			reqCopy.Header = frequestHeaderClone(freq.Header)
			if !hasExplicitCookie {
				for _, c := range jar.Cookies(freq.URL) {
					reqCopy.AddCookie(c)
				}
			}
			reqHeaderSnap = reqCopy.Header
		}

		resp, err := client.Do(freq)
		if err != nil {
			if debugEnabled {
				reqCopy := *freq
				reqCopy.Header = reqHeaderSnap
				appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, 0, fmt.Sprintf("error: %v", err), nil, nil, false))
			}
			writeBridgeError(w, http.StatusBadGateway, err.Error())
			return
		}
		defer resp.Body.Close()

		if redirectMode == "error" && resp.StatusCode >= 300 && resp.StatusCode <= 399 {
			if debugEnabled {
				reqCopy := *freq
				reqCopy.Header = reqHeaderSnap
				appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, nil, false))
			}
			writeBridgeError(w, http.StatusBadGateway, fmt.Sprintf("unexpected redirect (%d) with redirect: 'error'", resp.StatusCode))
			return
		}

		data, err := readDecompressedResponseBody(resp, maxJSFetchBodyBytes)
		if err != nil {
			if debugEnabled {
				reqCopy := *freq
				reqCopy.Header = reqHeaderSnap
				appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, nil, false))
			}
			writeBridgeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if debugEnabled {
			reqCopy := *freq
			reqCopy.Header = reqHeaderSnap
			appendDebug(formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, data, len(data) > maxDebugBodyBytes))
		}

		statusText := resp.Status
		if idx := strings.IndexByte(statusText, ' '); idx > 0 {
			statusText = statusText[idx+1:]
		}
		finalURL := targetURL
		redirected := false
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
			redirected = finalURL != targetURL
			recordJarURL(resp.Request.URL)
		}

		stateMu.Lock()
		lastStatus = resp.StatusCode
		stateMu.Unlock()

		var hdrPairs [][2]string
		for k, vals := range resp.Header {
			for _, v := range vals {
				hdrPairs = append(hdrPairs, [2]string{k, v})
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":      resp.StatusCode,
			"status_text": statusText,
			"url":         finalURL,
			"redirected":  redirected,
			"headers":     hdrPairs,
			"body_base64": base64.StdEncoding.EncodeToString(data),
		})
	})

	bridgeMux.HandleFunc("POST /result", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Qdgo-Bridge-Token") != bridgeToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var payload struct {
			Value any `json:"value"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 1024*1024)).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		stateMu.Lock()
		hasResult = true
		resultValue = payload.Value
		stateMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return jsRunResult{Success: false, Message: fmt.Sprintf("start fetch bridge: %v", err)}
	}
	bridgeURL := "http://" + ln.Addr().String()
	bridgeSrv := &http.Server{
		Handler:           bridgeMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = bridgeSrv.Serve(ln) }()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = bridgeSrv.Shutdown(shutCtx)
	}()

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

	// Execute: bun --cwd <taskDir> --env-file .env task.js
	cmd := exec.Command(bunBin, "--cwd", taskDir, "--env-file", ".env", "task.js")
	cmd.Dir = taskDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		"QDGO_BRIDGE_URL="+bridgeURL,
		"QDGO_BRIDGE_TOKEN="+bridgeToken,
	)

	var outBuf cappedBuffer
	outBuf.limit = 64 * 1024
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Start(); err != nil {
		return finish(jsRunResult{
			Success: false,
			Message: fmt.Sprintf("start bun error: %v", err),
		})
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var runErr error
	select {
	case runErr = <-waitCh:
	case <-runCtx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-waitCh
		stateMu.Lock()
		ls, cu, dbg := lastStatus, cookiesUsed, debugBuf.String()
		stateMu.Unlock()
		return finish(jsRunResult{
			Success:     false,
			HTTPStatus:  ls,
			CookiesUsed: cu,
			Message:     fmt.Sprintf("JS timeout/canceled: %v", runCtx.Err()),
			Snippet:     truncateSnippet(strings.TrimSpace(outBuf.String()), 1000),
			DebugLog:    dbg,
		})
	}

	stateMu.Lock()
	ls := lastStatus
	cu := cookiesUsed
	if cdpProxy != nil {
		cu += cdpProxy.CookiesInjected()
	}
	dbg := debugBuf.String()
	gotResult := hasResult
	retVal := resultValue
	urlsSnap := append([]*url.URL(nil), jarURLs...)
	stateMu.Unlock()

	snippet := truncateSnippet(strings.TrimSpace(outBuf.String()), 1000)
	if snippet == "" && ls > 0 {
		snippet = fmt.Sprintf("last HTTP status: %d", ls)
	}

	if runErr != nil {
		if task.CacheCookie && cm.isCloudCookie && ls > 0 && runCtx.Err() == nil {
			_ = r.store.MarkTaskCookieCacheStale(task.ID)
		}
		msg := fmt.Sprintf("bun exited with error: %v", runErr)
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			msg = fmt.Sprintf("JS exited with non-zero code %d", exitErr.ExitCode())
		}
		return finish(jsRunResult{
			Success:     false,
			HTTPStatus:  ls,
			CookiesUsed: cu,
			Message:     msg,
			Snippet:     snippet,
			DebugLog:    dbg,
		})
	}

	var ret jsReturnEval
	if gotResult {
		ret = evalAnyReturnValue(retVal)
	} else {
		ret = jsReturnEval{Success: true, Message: "JS completed"}
	}

	if len(ret.UpdateEnv) > 0 && task.ID > 0 {
		if err := r.store.MergeTaskEnv(task.ID, ret.UpdateEnv); err != nil {
			ret.Message = fmt.Sprintf("%s (update_env error: %v)", ret.Message, err)
		}
	}
	if ret.ClearLocalStorage && task.ID > 0 {
		if err := r.store.DeleteTaskEnvKeys(task.ID, []string{localStorageEnvKey}); err != nil {
			ret.Message = fmt.Sprintf("%s (clear_local_storage error: %v)", ret.Message, err)
		}
	} else if ret.UpdateLocalStorage && task.ID > 0 && cdpProxy != nil {
		if lsMap, usedCDP, lsErr := cdpProxy.CollectLocalStorage(runCtx); lsErr != nil {
			ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, lsErr)
		} else if usedCDP {
			if len(lsMap) == 0 {
				if err := r.store.DeleteTaskEnvKeys(task.ID, []string{localStorageEnvKey}); err != nil {
					ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, err)
				}
			} else if lsBytes, mErr := json.Marshal(lsMap); mErr == nil {
				if err := r.store.MergeTaskEnv(task.ID, map[string]string{localStorageEnvKey: string(lsBytes)}); err != nil {
					ret.Message = fmt.Sprintf("%s (update_local_storage error: %v)", ret.Message, err)
				}
			}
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
		urlsSnap = append([]*url.URL(nil), jarURLs...)
		stateMu.Unlock()
		payload := buildJarCookiePayload(jar, urlsSnap)
		if b, err := json.Marshal(payload); err == nil {
			_ = r.store.SetTaskCookieCache(task.ID, selfManagedCookieSourceID, string(b))
		}
	} else if ret.Success {
		if task.CacheCookie && cm.isCloudCookie && !cm.fromCache && cm.payload != nil {
			r.saveTaskCookieCache(task.ID, cm.cookieSourceID, cm.payload, cm.collectedCookies())
		}
	} else if task.CacheCookie && cm.isCloudCookie && ls > 0 && runCtx.Err() == nil {
		_ = r.store.MarkTaskCookieCacheStale(task.ID)
	}

	return finish(jsRunResult{
		Success:     ret.Success,
		HTTPStatus:  ls,
		CookiesUsed: cu,
		Message:     ret.Message,
		Snippet:     snippet,
		DebugLog:    dbg,
	})
}

type bunClientKey struct {
	follow         bool
	explicitCookie bool
}

type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 && b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func frequestHeaderClone(h fhttp.Header) fhttp.Header {
	out := make(fhttp.Header, len(h))
	for k, v := range h {
		cp := make([]string, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func writeBridgeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func randomHexToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func evalAnyReturnValue(val any) jsReturnEval {
	if val == nil {
		return jsReturnEval{Success: true, Message: "JS completed"}
	}
	if obj, ok := val.(map[string]any); ok {
		res := jsReturnEval{Success: true, Message: "JS completed"}
		if exitVal, exists := obj["exit_status"]; exists && exitVal != nil {
			res.Success, res.Message = evalAnyExitCode(exitVal)
		}
		if envVal, exists := obj["update_env"]; exists && envVal != nil {
			if envMap, ok := envVal.(map[string]any); ok && len(envMap) > 0 {
				res.UpdateEnv = make(map[string]string, len(envMap))
				for k, v := range envMap {
					if v == nil {
						continue
					}
					res.UpdateEnv[k] = fmt.Sprint(v)
				}
			}
		}
		if cookieVal, exists := obj["update_cookies"]; exists && cookieVal != nil {
			if b, ok := cookieVal.(bool); ok {
				res.UpdateCookies = b
			}
		}
		if clearVal, exists := obj["clear_cookies"]; exists && clearVal != nil {
			if b, ok := clearVal.(bool); ok {
				res.ClearCookies = b
			}
		}
		if lsVal, exists := obj["update_local_storage"]; exists && lsVal != nil {
			if b, ok := lsVal.(bool); ok {
				res.UpdateLocalStorage = b
			}
		}
		if clearLSVal, exists := obj["clear_local_storage"]; exists && clearLSVal != nil {
			if b, ok := clearLSVal.(bool); ok {
				res.ClearLocalStorage = b
			}
		}
		return res
	}
	ok, msg := evalAnyExitCode(val)
	if !ok || strings.HasPrefix(msg, "JS exited with") {
		return jsReturnEval{Success: ok, Message: msg}
	}
	return jsReturnEval{Success: true, Message: "JS completed"}
}

func evalAnyExitCode(val any) (bool, string) {
	switch v := val.(type) {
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
		if v != 0 {
			return false, fmt.Sprintf("JS exited with non-zero code %v", v)
		}
		return true, "JS exited with 0"
	default:
		return true, "JS completed"
	}
}

func buildBunDotEnv(envVars map[string]string, cdpURL string, ocrURL string, task store.Task, profile store.Profile) string {
	merged := make(map[string]string, len(envVars)+12)
	for k, v := range envVars {
		merged[k] = v
	}
	if _, ok := merged["CDP_URL"]; !ok && strings.TrimSpace(cdpURL) != "" {
		merged["CDP_URL"] = strings.TrimSpace(cdpURL)
	}
	if _, ok := merged["OCR_URL"]; !ok && strings.TrimSpace(ocrURL) != "" {
		merged["OCR_URL"] = strings.TrimSpace(ocrURL)
	}
	merged["PROFILE_ID"] = strconv.FormatInt(profile.ID, 10)
	merged["PROFILE_NAME"] = profile.Name
	merged["PROFILE_TLS"] = profile.TLSProfile
	merged["PROFILE_USER_AGENT"] = profile.UserAgent
	merged["PROFILE_ACCEPT_LANGUAGE"] = profile.AcceptLanguage
	merged["TASK_ID"] = strconv.FormatInt(task.ID, 10)
	merged["TASK_NAME"] = task.Name
	merged["TASK_URL"] = task.URL

	keys := make([]string, 0, len(merged))
	for k := range merged {
		if strings.TrimSpace(k) == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(strconv.Quote(merged[k]))
		sb.WriteByte('\n')
	}
	return sb.String()
}

// extractJSDependencies scans JS source for external package imports/requires.
func extractJSDependencies(script string) []string {
	stripped := stripJSComments(script)
	seen := make(map[string]struct{})
	var deps []string
	addPkg := func(spec string) {
		pkg := normalizePackageName(spec)
		if pkg == "" {
			return
		}
		if _, ok := seen[pkg]; !ok {
			seen[pkg] = struct{}{}
			deps = append(deps, pkg)
		}
	}

	// Scan for:
	// 1. import ... from 'pkg' / import 'pkg'
	// 2. import('pkg')
	// 3. require('pkg')
	n := len(stripped)
	for i := 0; i < n; i++ {
		if isIdentStart(stripped[i]) {
			start := i
			for i < n && isIdentPart(stripped[i]) {
				i++
			}
			word := stripped[start:i]
			switch word {
			case "import":
				// Look ahead for either `import 'pkg'`, `import('pkg')`, or `... from 'pkg'`
				j := skipWS(stripped, i)
				if j < n && (stripped[j] == '\'' || stripped[j] == '"') {
					if spec, end, ok := readJSString(stripped, j); ok {
						addPkg(spec)
						i = end
						continue
					}
					continue
				}
				if j < n && stripped[j] == '(' {
					k := skipWS(stripped, j+1)
					if k < n && (stripped[k] == '\'' || stripped[k] == '"') {
						if spec, end, ok := readJSString(stripped, k); ok {
							addPkg(spec)
							i = end
							continue
						}
					}
					continue
				}
				// Scan forward until ';' or 'from'
				advanced := false
				for k := j; k < n; k++ {
					if stripped[k] == ';' {
						break
					}
					if stripped[k] == '\'' || stripped[k] == '"' {
						_, end, ok := readJSString(stripped, k)
						if ok {
							k = end
						}
						continue
					}
					if k+4 <= n && stripped[k:k+4] == "from" && (k == 0 || !isIdentPart(stripped[k-1])) && (k+4 == n || !isIdentPart(stripped[k+4])) {
						m := skipWS(stripped, k+4)
						if m < n && (stripped[m] == '\'' || stripped[m] == '"') {
							if spec, end, ok := readJSString(stripped, m); ok {
								addPkg(spec)
								i = end
								advanced = true
							}
						}
						break
					}
				}
				if advanced {
					continue
				}
			case "require":
				j := skipWS(stripped, i)
				if j < n && stripped[j] == '(' {
					k := skipWS(stripped, j+1)
					if k < n && (stripped[k] == '\'' || stripped[k] == '"') {
						if spec, end, ok := readJSString(stripped, k); ok {
							addPkg(spec)
							i = end
							continue
						}
					}
				}
			}
			i--
		} else if stripped[i] == '\'' || stripped[i] == '"' || stripped[i] == '`' {
			_, end, ok := readJSString(stripped, i)
			if ok {
				i = end
			}
		}
	}

	sort.Strings(deps)
	return deps
}

func normalizePackageName(spec string) string {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return ""
	}
	if strings.Contains(spec, "://") || strings.HasPrefix(spec, "data:") || strings.HasPrefix(spec, "node:") || strings.HasPrefix(spec, "bun:") {
		return ""
	}
	var pkg string
	if strings.HasPrefix(spec, "@") {
		parts := strings.SplitN(spec, "/", 3)
		if len(parts) < 2 || parts[1] == "" {
			return ""
		}
		pkg = parts[0] + "/" + parts[1]
	} else {
		parts := strings.SplitN(spec, "/", 2)
		pkg = parts[0]
	}
	if _, isBuiltin := builtinJSModules[pkg]; isBuiltin {
		return ""
	}
	return pkg
}

func stripJSComments(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	n := len(s)
	for i := 0; i < n; i++ {
		c := s[i]
		if c == '\'' || c == '"' || c == '`' {
			_, end, ok := readJSString(s, i)
			if ok {
				out.WriteString(s[i : end+1])
				i = end
				continue
			}
		}
		if c == '/' && i+1 < n {
			if s[i+1] == '/' {
				for i < n && s[i] != '\n' {
					i++
				}
				out.WriteByte('\n')
				continue
			}
			if s[i+1] == '*' {
				i += 2
				for i+1 < n && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				i++
				out.WriteByte(' ')
				continue
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

func readJSString(s string, start int) (string, int, bool) {
	if start >= len(s) {
		return "", start, false
	}
	quote := s[start]
	var val strings.Builder
	for i := start + 1; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i++
			val.WriteByte(s[i])
			continue
		}
		if c == quote {
			return val.String(), i, true
		}
		val.WriteByte(c)
	}
	return "", len(s) - 1, false
}

func skipWS(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func ensureBunDependencies(ctx context.Context, bunBin, dataDir, depsDir string, deps []string) error {
	if len(deps) == 0 {
		return nil
	}
	markerPath := filepath.Join(depsDir, ".qdgo-deps.json")
	nodeModulesDir := filepath.Join(depsDir, "node_modules")

	desiredBytes, _ := json.Marshal(deps)
	if existing, err := os.ReadFile(markerPath); err == nil && bytes.Equal(existing, desiredBytes) {
		if info, statErr := os.Stat(nodeModulesDir); statErr == nil && info.IsDir() {
			return nil
		}
	}

	existingDeps := make(map[string]string)
	pkgJSONPath := filepath.Join(depsDir, "package.json")
	if raw, err := os.ReadFile(pkgJSONPath); err == nil {
		var pkg struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if json.Unmarshal(raw, &pkg) == nil && pkg.Dependencies != nil {
			existingDeps = pkg.Dependencies
		}
	}

	nextDeps := make(map[string]string, len(deps))
	for _, d := range deps {
		if v, ok := existingDeps[d]; ok && v != "" {
			nextDeps[d] = v
		} else {
			nextDeps[d] = "latest"
		}
	}

	pkgDoc := map[string]any{
		"name":         "qdgo-task",
		"private":      true,
		"type":         "module",
		"dependencies": nextDeps,
	}
	pkgBytes, err := json.MarshalIndent(pkgDoc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(pkgJSONPath, append(pkgBytes, '\n'), 0o644); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, bunBin, "install")
	cmd.Dir = depsDir
	cacheDir := filepath.Join(dataDir, "bun-cache")
	_ = os.MkdirAll(cacheDir, 0o755)
	cmd.Env = append(os.Environ(), "BUN_INSTALL_CACHE_DIR="+cacheDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("bun install failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return os.WriteFile(markerPath, desiredBytes, 0o644)
}

func ensureNodeModulesSymlink(depsDir, taskDir string) error {
	src := filepath.Join(depsDir, "node_modules")
	dst := filepath.Join(taskDir, "node_modules")
	if target, err := os.Readlink(dst); err == nil && target == src {
		return nil
	}
	_ = os.RemoveAll(dst)
	return os.Symlink(src, dst)
}

// wrapBunUserScript keeps top-level import statements at module scope and wraps the
// remaining body in `export default async function __qdgoMain()` so top-level await
// and top-level `return` work identically to qdgo's goja runner.
func wrapBunUserScript(script string) string {
	lines := strings.Split(script, "\n")
	var imports []string
	var body []string
	inImportBlock := false
	hasExportDefault := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "export default") {
			hasExportDefault = true
		}
		if inImportBlock {
			imports = append(imports, line)
			if strings.Contains(trimmed, "from ") || strings.HasSuffix(trimmed, ";") || strings.HasPrefix(trimmed, "}") {
				if !strings.HasPrefix(trimmed, "{") || strings.Contains(trimmed, "from ") {
					inImportBlock = false
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "import ") && !strings.HasPrefix(trimmed, "import(") {
			imports = append(imports, line)
			// Multi-line import `{ ... } from '...'`
			if strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "}") {
				inImportBlock = true
			}
			continue
		}
		body = append(body, line)
	}

	if hasExportDefault {
		return script
	}

	bodyStr := rewriteTrailingExpressionToReturn(strings.Join(body, "\n"))

	var sb strings.Builder
	for _, imp := range imports {
		sb.WriteString(imp)
		sb.WriteByte('\n')
	}
	sb.WriteString("export default async function __qdgoMain() {\n")
	sb.WriteString(bodyStr)
	if !strings.HasSuffix(bodyStr, "\n") {
		sb.WriteByte('\n')
	}
	sb.WriteString("}\n")
	return sb.String()
}

// rewriteTrailingExpressionToReturn rewrites a trailing ExpressionStatement
// (such as an `(async () => { ... })()` IIFE) to `return <expr>` so that
// `__qdgoMain()` awaits it and preserves completion-value semantics like goja.
func rewriteTrailingExpressionToReturn(body string) string {
	if strings.TrimSpace(body) == "" {
		return body
	}
	const prefix = "async function __qdgoMain() {\n"
	wrapped := prefix + body + "\n}"
	prog, err := parser.ParseFile(nil, "", wrapped, 0)
	if err == nil && len(prog.Body) == 1 {
		if fnDecl, ok := prog.Body[0].(*ast.FunctionDeclaration); ok && fnDecl.Function != nil && fnDecl.Function.Body != nil && len(fnDecl.Function.Body.List) > 0 {
			stmts := fnDecl.Function.Body.List
			lastIdx := len(stmts) - 1
			exprStmt, ok := stmts[lastIdx].(*ast.ExpressionStatement)
			if !ok || exprStmt.Expression == nil {
				return body
			}
			startBound := len(prefix)
			if lastIdx > 0 {
				startBound = int(stmts[lastIdx-1].Idx1()) - 1
			}
			exprStart := int(exprStmt.Idx0()) - 1
			if startBound < 0 || exprStart < startBound || exprStart > len(wrapped) {
				return body
			}
			pos := skipTriviaAndSemicolons(wrapped, startBound, exprStart)
			relPos := pos - len(prefix)
			if relPos < 0 || relPos > len(body) {
				return body
			}
			return body[:relPos] + "return " + body[relPos:]
		}
	}

	// Fallback if body uses newer ES syntax unsupported by goja's parser:
	// handle a standalone `(async ...)()` IIFE.
	pos := skipTriviaAndSemicolons(body, 0, len(body))
	trimmed := strings.TrimSpace(body[pos:])
	if strings.HasPrefix(trimmed, "(async") &&
		(strings.HasSuffix(trimmed, ")()") || strings.HasSuffix(trimmed, ")();") ||
			strings.HasSuffix(trimmed, "())") || strings.HasSuffix(trimmed, "());")) {
		return body[:pos] + "return " + body[pos:]
	}
	return body
}

const bunRunnerEntryScript = `const __origFetch = globalThis.fetch.bind(globalThis);
const __bridgeURL = process.env.QDGO_BRIDGE_URL || "";
const __bridgeToken = process.env.QDGO_BRIDGE_TOKEN || "";
const __cdpURL = (process.env.CDP_URL || "").trim();
const __ocrURL = (process.env.OCR_URL || "").trim();

function __shouldBypassBridge(rawUrl) {
  if (!rawUrl) return false;
  if (__bridgeURL && rawUrl.startsWith(__bridgeURL)) return true;
  if (__cdpURL) {
    try {
      const u = new URL(rawUrl);
      const c = new URL(__cdpURL);
      if (u.origin === c.origin) return true;
    } catch {}
  }
  if (__ocrURL) {
    try {
      const u = new URL(rawUrl);
      const o = new URL(__ocrURL);
      if (u.origin === o.origin) return true;
    } catch {}
  }
  return false;
}

function __toBase64(bytes) {
  return Buffer.from(bytes).toString("base64");
}

function __fromBase64(b64) {
  if (!b64) return new Uint8Array(0);
  return new Uint8Array(Buffer.from(b64, "base64"));
}

globalThis.fetch = async function qdgoFetch(input, init = {}) {
  let urlStr = "";
  let method = "GET";
  const hdrs = {};
  let redirect = "follow";
  let bodyBuf = null;

  if (input instanceof Request) {
    urlStr = input.url;
    method = input.method || "GET";
    redirect = input.redirect || "follow";
    input.headers.forEach((v, k) => { hdrs[k] = v; });
    if (input.body !== null && method !== "GET" && method !== "HEAD") {
      bodyBuf = new Uint8Array(await input.arrayBuffer());
    }
  } else {
    urlStr = String(input);
  }

  if (init && typeof init === "object") {
    if (init.method) method = String(init.method).toUpperCase();
    if (init.redirect) redirect = String(init.redirect).toLowerCase();
    if (init.headers) {
      const h = new Headers(init.headers);
      h.forEach((v, k) => { hdrs[k] = v; });
    }
    if (init.body !== undefined && init.body !== null) {
      if (typeof init.body === "string") {
        bodyBuf = new TextEncoder().encode(init.body);
      } else if (init.body instanceof ArrayBuffer) {
        bodyBuf = new Uint8Array(init.body);
      } else if (ArrayBuffer.isView(init.body)) {
        bodyBuf = new Uint8Array(init.body.buffer, init.body.byteOffset, init.body.byteLength);
      } else if (init.body instanceof URLSearchParams) {
        bodyBuf = new TextEncoder().encode(init.body.toString());
        if (!Object.keys(hdrs).some((k) => k.toLowerCase() === "content-type")) {
          hdrs["content-type"] = "application/x-www-form-urlencoded;charset=UTF-8";
        }
      } else if (typeof Blob !== "undefined" && init.body instanceof Blob) {
        bodyBuf = new Uint8Array(await init.body.arrayBuffer());
      } else {
        bodyBuf = new TextEncoder().encode(String(init.body));
      }
    }
  }

  if (!__bridgeURL || __shouldBypassBridge(urlStr)) {
    return __origFetch(input, init);
  }

  const bridgeResp = await __origFetch(__bridgeURL + "/fetch", {
    method: "POST",
    headers: {
      "content-type": "application/json",
      "x-qdgo-bridge-token": __bridgeToken,
    },
    body: JSON.stringify({
      url: urlStr,
      method,
      headers: hdrs,
      body_base64: bodyBuf ? __toBase64(bodyBuf) : "",
      has_body: bodyBuf !== null,
      redirect,
    }),
  });

  const data = await bridgeResp.json();
  if (!bridgeResp.ok || data.error) {
    throw new TypeError(data.error || ("qdgo fetch bridge error: HTTP " + bridgeResp.status));
  }

  const respHeaders = new Headers();
  if (Array.isArray(data.headers)) {
    for (const pair of data.headers) {
      if (Array.isArray(pair) && pair.length >= 2) {
        respHeaders.append(pair[0], pair[1]);
      }
    }
  }

  const respBytes = __fromBase64(data.body_base64 || "");
  const response = new Response(respBytes, {
    status: data.status || 200,
    statusText: data.status_text || "",
    headers: respHeaders,
  });
  try {
    Object.defineProperty(response, "url", { value: data.url || urlStr });
    Object.defineProperty(response, "redirected", { value: Boolean(data.redirected) });
  } catch {}
  return response;
};

let __ret;
let __exitCode = 0;
try {
  const __mod = await import("./_qdgo_user.mjs");
  if (typeof __mod.default === "function") {
    __ret = await __mod.default();
  } else {
    __ret = __mod.default;
  }
} catch (err) {
  console.error(err);
  __exitCode = 1;
} finally {
  if (__bridgeURL && __ret !== undefined) {
    try {
      await __origFetch(__bridgeURL + "/result", {
        method: "POST",
        headers: {
          "content-type": "application/json",
          "x-qdgo-bridge-token": __bridgeToken,
        },
        body: JSON.stringify({ value: __ret }),
      });
    } catch {}
  }
}
process.exit(__exitCode);
`

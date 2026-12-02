package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/fluxcd/pkg/envsubst"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/store"
)

type TLSProfileInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	ChromeMajor string `json:"chrome_major"`
	DefaultUA   string `json:"default_ua"`
}

type tlsPreset struct {
	Info    TLSProfileInfo
	Profile profiles.ClientProfile
}

var tlsPresets = []tlsPreset{
	{
		Info: TLSProfileInfo{
			ID:          "latest",
			Label:       "Latest Built-in Chrome (Windows 11 x86_64) [Chrome 154]",
			ChromeMajor: "154",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_154,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_154",
			Label:       "Chrome 154 (Windows 11 x86_64)",
			ChromeMajor: "154",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_154,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_154_psk",
			Label:       "Chrome 154 PSK (Windows 11 x86_64)",
			ChromeMajor: "154",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_154_PSK,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_152",
			Label:       "Chrome 152 (Windows 11 x86_64)",
			ChromeMajor: "152",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_152,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_150",
			Label:       "Chrome 150 (Windows 11 x86_64)",
			ChromeMajor: "150",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_150,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_146",
			Label:       "Chrome 146 (Windows 11 x86_64)",
			ChromeMajor: "146",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_146,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_144",
			Label:       "Chrome 144 (Windows 11 x86_64)",
			ChromeMajor: "144",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_144,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_133",
			Label:       "Chrome 133 (Windows 11 x86_64)",
			ChromeMajor: "133",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_133,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_131",
			Label:       "Chrome 131 (Windows 11 x86_64)",
			ChromeMajor: "131",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_131,
	},
}

func AvailableTLSProfiles() []TLSProfileInfo {
	out := make([]TLSProfileInfo, len(tlsPresets))
	for i, p := range tlsPresets {
		out[i] = p.Info
	}
	return out
}

func lookupTLSPreset(id string) tlsPreset {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, p := range tlsPresets {
		if p.Info.ID == norm {
			return p
		}
	}
	return tlsPresets[0]
}

type Runner struct {
	store    *store.Store
	notifier *notify.TelegramNotifier
	dataDir  string

	mu         sync.Mutex
	nextRunID  uint64
	activeRuns map[int64]map[uint64]context.CancelFunc
}

func NewRunner(st *store.Store, notifier *notify.TelegramNotifier) *Runner {
	return &Runner{
		store:      st,
		notifier:   notifier,
		activeRuns: make(map[int64]map[uint64]context.CancelFunc),
	}
}

// SetDataDir sets the qdgo data directory used for per-task/template full-runtime workspaces and binaries.
func (r *Runner) SetDataDir(dir string) {
	r.mu.Lock()
	r.dataDir = dir
	r.mu.Unlock()
}

// DataDir returns the configured qdgo data directory.
func (r *Runner) DataDir() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dataDir
}

func (r *Runner) registerActiveRun(ctx context.Context, taskID int64) (context.Context, context.CancelFunc) {
	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	if r.activeRuns == nil {
		r.activeRuns = make(map[int64]map[uint64]context.CancelFunc)
	}
	r.nextRunID++
	runID := r.nextRunID
	runs := r.activeRuns[taskID]
	if runs == nil {
		runs = make(map[uint64]context.CancelFunc)
		r.activeRuns[taskID] = runs
	}
	runs[runID] = cancel
	r.mu.Unlock()

	return runCtx, func() {
		cancel()
		r.mu.Lock()
		if runs := r.activeRuns[taskID]; runs != nil {
			delete(runs, runID)
			if len(runs) == 0 {
				delete(r.activeRuns, taskID)
			}
		}
		r.mu.Unlock()
	}
}

// CancelTask cancels all currently running instances of taskID regardless of trigger source.
func (r *Runner) CancelTask(taskID int64) {
	if taskID <= 0 {
		return
	}
	r.mu.Lock()
	runs := r.activeRuns[taskID]
	if len(runs) == 0 {
		r.mu.Unlock()
		return
	}
	cancels := make([]context.CancelFunc, 0, len(runs))
	for _, cancel := range runs {
		cancels = append(cancels, cancel)
	}
	r.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

type RunOptions struct {
	SuppressNotify bool
	Debug          bool
}

func (r *Runner) RunTask(ctx context.Context, taskID int64, triggeredBy string) (store.TaskLog, error) {
	return r.RunTaskWithConfig(ctx, taskID, triggeredBy, RunOptions{})
}

func (r *Runner) RunTaskWithOptions(ctx context.Context, taskID int64, triggeredBy string, suppressNotify bool) (store.TaskLog, error) {
	return r.RunTaskWithConfig(ctx, taskID, triggeredBy, RunOptions{SuppressNotify: suppressNotify})
}

func (r *Runner) RunTaskWithDebug(ctx context.Context, taskID int64, triggeredBy string, debug bool) (store.TaskLog, error) {
	return r.RunTaskWithConfig(ctx, taskID, triggeredBy, RunOptions{Debug: debug})
}

func (r *Runner) RunTaskWithConfig(ctx context.Context, taskID int64, triggeredBy string, opts RunOptions) (store.TaskLog, error) {
	started := time.Now()
	runCtx, runCancel := r.registerActiveRun(ctx, taskID)
	defer runCancel()
	ctx = runCtx

	task, err := r.store.GetTask(taskID)
	if err != nil {
		return store.TaskLog{}, err
	}
	profile, err := r.store.GetProfile(task.ProfileID)
	if err != nil {
		return store.TaskLog{}, fmt.Errorf("load profile %d: %w", task.ProfileID, err)
	}

	debugEnabled := task.DebugMode || opts.Debug

	logEntry := store.TaskLog{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProfileName: profile.Name,
		Status:      "failed",
		TriggeredBy: triggeredBy,
	}

	var cookieRes resolvedCookies

	finalize := func(status string, httpStatus int, cookiesUsed int, msg string, snippet string, debugLog string) (store.TaskLog, error) {
		if cookieRes.IsCloudCookie && cookieRes.CookieSourceSlot == -1 && cookieRes.Payload != nil && cookieRes.Payload.Slot > 0 {
			rotate := status != "success"
			_ = r.store.SetTaskCloudCookieSlotState(task.ID, cookieRes.CookieSourceID, cookieRes.Payload.Slot, rotate)
			if rotate && task.CacheCookie {
				_ = r.store.MarkTaskCookieCacheStale(task.ID)
			}
		}
		logEntry.Status = status
		logEntry.HTTPStatus = httpStatus
		logEntry.CookiesUsed = cookiesUsed
		logEntry.DurationMs = time.Since(started).Milliseconds()
		logEntry.Message = msg
		logEntry.ResponseSnippet = snippet
		if debugEnabled {
			logEntry.DebugLog = debugLog
			logEntry.HasDebugLog = debugLog != ""
		}

		_ = r.store.InsertTaskLog(&logEntry)
		_ = r.store.UpdateTaskRunResult(task.ID, status, httpStatus, msg, started)

		if !opts.SuppressNotify {
			r.NotifyTaskResult(ctx, task, logEntry)
		}
		return logEntry, nil
	}

	// 0. Resolve Env variables (Profile Env + Task Env + once-resolved URL)
	envVars := make(map[string]string)
	if profile.EnvID != nil && *profile.EnvID > 0 {
		env, err := r.store.GetEnv(*profile.EnvID)
		if err != nil {
			return finalize("failed", 0, 0, fmt.Sprintf("load env %d: %v", *profile.EnvID, err), "", "")
		}
		for k, v := range env.Vars {
			envVars[k] = v
		}
	}
	if task.Env != "" {
		taskEnvVars, err := store.ParseDotEnv(task.Env)
		if err != nil {
			return finalize("failed", 0, 0, fmt.Sprintf("parse task env: %v", err), "", "")
		}
		for k, v := range taskEnvVars {
			envVars[k] = v
		}
	}

	resolvedTask := task
	resolvedProfile := profile

	// Resolve task.URL once before writing it to envVars["URL"] to avoid recursive expansion.
	if resolvedTask.URL != "" {
		mapping := func(key string) (string, bool) {
			val, ok := envVars[key]
			return val, ok
		}
		resolvedURL, err := envsubst.Eval(resolvedTask.URL, mapping)
		if err != nil {
			return finalize("failed", 0, 0, fmt.Sprintf("envsubst error: url: %v", err), "", "")
		}
		resolvedTask.URL = resolvedURL
		envVars["URL"] = resolvedURL
	}

	if task.TaskType == "js" {
		if task.TemplateID != nil && *task.TemplateID > 0 {
			tpl, err := r.store.GetTemplate(*task.TemplateID)
			if err != nil {
				return finalize("failed", 0, 0, fmt.Sprintf("load template %d: %v", *task.TemplateID, err), "", "")
			}
			resolvedTask.Script = tpl.Script
			if tpl.FullRuntime {
				resolvedTask.FullRuntime = true
			}
		}
		if len(resolvedProfile.CustomHeaders) > 0 {
			mapping := func(key string) (string, bool) {
				val, ok := envVars[key]
				return val, ok
			}
			if hdrs, err := evalStringMap(resolvedProfile.CustomHeaders, mapping, "profile header"); err == nil {
				resolvedProfile.CustomHeaders = hdrs
			}
		}
		var res jsRunResult
		if resolvedTask.FullRuntime {
			res = r.runBunJSTask(ctx, resolvedTask, resolvedProfile, envVars, debugEnabled)
		} else {
			res = r.runJSTask(ctx, resolvedTask, resolvedProfile, envVars, debugEnabled)
		}
		status := "failed"
		if res.Success {
			status = "success"
		}
		return finalize(status, res.HTTPStatus, res.CookiesUsed, res.Message, res.Snippet, res.DebugLog)
	}
	if task.TaskType == "" || task.TaskType == "url" {
		var err error
		resolvedTask, resolvedProfile, err = substituteTaskVars(resolvedTask, resolvedProfile, envVars)
		if err != nil {
			return finalize("failed", 0, 0, fmt.Sprintf("envsubst error: %v", err), "", "")
		}
	}

	// 1. Resolve Cookies
	cookieRes, err = r.resolveCookies(ctx, resolvedTask, resolvedTask.URL, resolvedProfile)
	if err != nil {
		return finalize("failed", 0, 0, fmt.Sprintf("cookie error: %v", err), "", "")
	}
	cookieHeader := cookieRes.Header
	cookiesUsed := cookieRes.Count

	var (
		statusCode  int
		headersText string
		respText    string
		snippet     string
		debugLog    string
	)

	if resolvedTask.RealBrowser {
		cfg, cfgErr := r.store.GetSettings()
		if cfgErr != nil {
			return finalize("failed", 0, cookiesUsed, fmt.Sprintf("load settings: %v", cfgErr), "", "")
		}
		cdpURL := strings.TrimSpace(cfg.BrowserCDPURL)
		if cdpURL == "" {
			return finalize("failed", 0, cookiesUsed, "real browser mode requires browser_cdp_url to be configured in Settings", "", "")
		}
		statusCode, headersText, respText, debugLog, err = r.runRealBrowserTask(ctx, cdpURL, resolvedTask, resolvedProfile, cookieRes, debugEnabled)
		snippet = truncateSnippet(respText, 1000)
		if err != nil {
			return finalize("failed", statusCode, cookiesUsed, err.Error(), snippet, debugLog)
		}
	} else {
		// 2. Build tls-client
		preset := lookupTLSPreset(resolvedProfile.TLSProfile)
		timeout := resolvedTask.TimeoutSeconds
		if timeout <= 0 {
			timeout = 30
		}
		options := []tls_client.HttpClientOption{
			tls_client.WithTimeoutSeconds(timeout),
			tls_client.WithClientProfile(preset.Profile),
		}
		if !resolvedTask.FollowRedirects {
			options = append(options, tls_client.WithNotFollowRedirects())
		}
		if strings.TrimSpace(resolvedProfile.ProxyURL) != "" {
			options = append(options, tls_client.WithProxyUrl(strings.TrimSpace(resolvedProfile.ProxyURL)))
		}

		client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
		if err != nil {
			return finalize("failed", 0, cookiesUsed, fmt.Sprintf("tls client init error: %v", err), "", "")
		}

		// 3. Construct request with Windows 11 x86_64 en-US Chrome headers
		method := strings.ToUpper(strings.TrimSpace(resolvedTask.Method))
		if method == "" {
			method = http.MethodGet
		}
		var bodyReader io.Reader
		if resolvedTask.Body != "" && method != http.MethodGet && method != http.MethodHead {
			bodyReader = strings.NewReader(resolvedTask.Body)
		}
		req, err := http.NewRequestWithContext(ctx, method, resolvedTask.URL, bodyReader)
		if err != nil {
			return finalize("failed", 0, cookiesUsed, fmt.Sprintf("build request error: %v", err), "", "")
		}

		applyBrowserHeaders(req, preset, resolvedProfile, resolvedTask, cookieHeader)

		var reqHeaderSnap http.Header
		if debugEnabled {
			reqHeaderSnap = req.Header.Clone()
		}

		// 4. Execute request
		resp, err := client.Do(req)
		if err != nil {
			var dbg string
			if debugEnabled {
				reqCopy := *req
				reqCopy.Header = reqHeaderSnap
				dbg = formatDebugHTTPExchange(preset.Info.ID, &reqCopy, 0, fmt.Sprintf("error: %v", err), nil, nil, false)
			}
			return finalize("failed", 0, cookiesUsed, fmt.Sprintf("http request error: %v", err), "", dbg)
		}
		defer resp.Body.Close()

		readLimit := int64(512 * 1024)
		if debugEnabled {
			readLimit = maxDebugBodyBytes + 1
		}
		respBytes, err := io.ReadAll(io.LimitReader(resp.Body, readLimit))
		if err != nil {
			var dbg string
			if debugEnabled {
				reqCopy := *req
				reqCopy.Header = reqHeaderSnap
				dbg = formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, nil, false)
			}
			return finalize("failed", resp.StatusCode, cookiesUsed, fmt.Sprintf("read response error: %v", err), "", dbg)
		}
		bodyTruncated := false
		if debugEnabled && len(respBytes) > maxDebugBodyBytes {
			bodyTruncated = true
			respBytes = truncateUTF8Bytes(respBytes, maxDebugBodyBytes)
		}
		statusCode = resp.StatusCode
		headersText = formatHeaders(resp.Header)
		respText = string(respBytes)
		snippet = truncateSnippet(respText, 1000)

		if debugEnabled {
			reqCopy := *req
			reqCopy.Header = reqHeaderSnap
			debugLog = formatDebugHTTPExchange(preset.Info.ID, &reqCopy, resp.StatusCode, resp.Status, resp.Header, respBytes, bodyTruncated)
		}
	}

	// 5. Evaluate result
	var assertion *store.Assertion
	if task.AssertionID != nil && *task.AssertionID > 0 {
		a, err := r.store.GetAssertion(*task.AssertionID)
		if err != nil {
			return finalize("failed", statusCode, cookiesUsed, fmt.Sprintf("load assertion %d: %v", *task.AssertionID, err), snippet, debugLog)
		}
		assertion = &a
	}
	ok, reason := evaluateResponseWithAssertion(statusCode, headersText, respText, task, assertion)
	if !ok {
		if task.CacheCookie && cookieRes.IsCloudCookie {
			_ = r.store.MarkTaskCookieCacheStale(task.ID)
		}
		return finalize("failed", statusCode, cookiesUsed, reason, snippet, debugLog)
	}
	if task.CacheCookie && cookieRes.IsCloudCookie && cookieRes.Payload != nil {
		if !cookieRes.FromCache || payloadCookieCount(cookieRes.Payload) != len(cookieRes.Matched) {
			r.saveTaskCookieCache(task.ID, cookieRes.CookieSourceID, cookieRes.Payload, cookieRes.Matched)
		}
	}
	return finalize("success", statusCode, cookiesUsed, reason, snippet, debugLog)
}

func (r *Runner) NotifyTaskResult(ctx context.Context, task store.Task, logEntry store.TaskLog) {
	if r.notifier == nil {
		return
	}
	cfg, cfgErr := r.store.GetSettings()
	if cfgErr != nil {
		return
	}
	if !r.notifier.ShouldNotify(task.NotifyPolicy, cfg.TelegramNotifyMode, logEntry.Status == "success") {
		return
	}
	if cfg.TelegramBotToken != "" && cfg.TelegramChatID != "" {
		_ = r.notifier.Send(ctx, cfg, notify.FormatCheckInMessage(logEntry, task.URL))
	}
}

type resolvedCookies struct {
	Header           string
	Count            int
	Matched          []cloudcookie.SerializedCookie
	IsCloudCookie    bool
	CookieSourceID   int64
	CookieSourceSlot int32
	FromCache        bool
	Payload          *cloudcookie.SlotDataPayload
}

func selectCloudCookieSlot(slots []cloudcookie.SlotSummary, lastSlot uint32, rotate bool) uint32 {
	if len(slots) == 0 {
		return 0
	}
	if lastSlot == 0 {
		return slots[0].Slot
	}
	if !rotate {
		for _, s := range slots {
			if s.Slot == lastSlot {
				return s.Slot
			}
		}
	}
	for _, s := range slots {
		if s.Slot > lastSlot {
			return s.Slot
		}
	}
	return slots[0].Slot
}

func selectBestSlotForURL(ctx context.Context, cc *cloudcookie.Client, slots []cloudcookie.SlotSummary, targetURL string) (*cloudcookie.SlotDataPayload, error) {
	if len(slots) == 0 {
		return nil, fmt.Errorf("no active cookie slots found in CloudCookie")
	}
	type slotFetchResult struct {
		payload *cloudcookie.SlotDataPayload
		score   cloudcookie.SlotCookieScore
		err     error
	}
	results := make([]slotFetchResult, len(slots))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, s := range slots {
		wg.Add(1)
		go func(idx int, summary cloudcookie.SlotSummary) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = slotFetchResult{err: ctx.Err()}
				return
			}
			payload, _, err := cc.GetSlotData(ctx, summary.Slot, true)
			if err != nil {
				results[idx] = slotFetchResult{err: err}
				return
			}
			if payload.Slot == 0 {
				payload.Slot = summary.Slot
			}
			results[idx] = slotFetchResult{
				payload: payload,
				score:   cloudcookie.ScoreSlotCookiesForURL(payload, targetURL, summary.UpdatedAt),
			}
		}(i, s)
	}
	wg.Wait()

	var (
		bestPayload *cloudcookie.SlotDataPayload
		bestScore   cloudcookie.SlotCookieScore
		firstErr    error
	)
	for _, res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = res.err
			}
			continue
		}
		if bestPayload == nil || res.score.BetterThan(bestScore) {
			bestPayload = res.payload
			bestScore = res.score
		}
	}
	if bestPayload == nil {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("no active cookie slots found in CloudCookie")
	}
	return bestPayload, nil
}

func (r *Runner) loadCloudCookiePayloadWithCache(ctx context.Context, task store.Task, cs store.CookieSource, targetURL string) (*cloudcookie.SlotDataPayload, bool, error) {
	if cs.Slot == -1 {
		var lastSlot uint32
		var rotate bool
		if task.ID > 0 {
			lastCSID, s, rot, err := r.store.GetTaskCloudCookieSlotState(task.ID)
			if err == nil && lastCSID == cs.ID {
				lastSlot = s
				rotate = rot
			}
		}

		if !rotate && lastSlot > 0 && task.CacheCookie && task.ID > 0 {
			cachedCSID, cachedJSON, stale, err := r.store.GetTaskCookieCache(task.ID)
			if err == nil && !stale && cachedCSID == cs.ID && cachedJSON != "" {
				var payload cloudcookie.SlotDataPayload
				if json.Unmarshal([]byte(cachedJSON), &payload) == nil {
					if payload.Slot == 0 {
						payload.Slot = lastSlot
					}
					if payload.Slot == lastSlot {
						return &payload, true, nil
					}
				}
			}
		}

		cc, err := cloudcookie.NewClient(cloudcookie.Config{
			ServerURL: cs.ServerURL,
			E2EKey:    cs.E2EKey,
			CacheTTL:  0, // always fresh on check-in
		})
		if err != nil {
			return nil, false, err
		}
		slots, err := cc.ListSlots(ctx, true)
		if err != nil {
			return nil, false, err
		}
		if len(slots) == 0 {
			return nil, false, fmt.Errorf("no active cookie slots found in CloudCookie")
		}

		// Initial run (no remembered slot yet): pick the slot with the newest matching cookies for targetURL.
		if lastSlot == 0 {
			payload, err := selectBestSlotForURL(ctx, cc, slots, targetURL)
			if err != nil {
				return nil, false, err
			}
			return payload, false, nil
		}

		chosenSlot := selectCloudCookieSlot(slots, lastSlot, rotate)
		payload, _, err := cc.GetSlotData(ctx, chosenSlot, true)
		if err != nil {
			if task.ID > 0 {
				_ = r.store.SetTaskCloudCookieSlotState(task.ID, cs.ID, chosenSlot, true)
			}
			return nil, false, err
		}
		if payload.Slot == 0 {
			payload.Slot = chosenSlot
		}
		return payload, false, nil
	}

	if cs.Slot == 0 {
		cc, err := cloudcookie.NewClient(cloudcookie.Config{
			ServerURL: cs.ServerURL,
			E2EKey:    cs.E2EKey,
			CacheTTL:  0, // always fresh on check-in
		})
		if err != nil {
			return nil, false, err
		}
		slots, err := cc.ListSlots(ctx, true)
		if err != nil {
			return nil, false, err
		}
		payload, err := selectBestSlotForURL(ctx, cc, slots, targetURL)
		if err != nil {
			return nil, false, err
		}
		return payload, false, nil
	}

	if task.CacheCookie && task.ID > 0 {
		cachedCSID, cachedJSON, stale, err := r.store.GetTaskCookieCache(task.ID)
		if err == nil && !stale && cachedCSID == cs.ID && cachedJSON != "" {
			var payload cloudcookie.SlotDataPayload
			if json.Unmarshal([]byte(cachedJSON), &payload) == nil {
				return &payload, true, nil
			}
		}
	}

	defaultSlot := uint32(cs.Slot)
	cc, err := cloudcookie.NewClient(cloudcookie.Config{
		ServerURL:   cs.ServerURL,
		E2EKey:      cs.E2EKey,
		DefaultSlot: defaultSlot,
		CacheTTL:    0, // always fresh on check-in
	})
	if err != nil {
		return nil, false, err
	}
	slotID, err := cc.ResolveSlot(ctx, &defaultSlot, true)
	if err != nil {
		return nil, false, err
	}
	payload, _, err := cc.GetSlotData(ctx, slotID, true)
	if err != nil {
		return nil, false, err
	}
	return payload, false, nil
}

func payloadCookieCount(p *cloudcookie.SlotDataPayload) int {
	if p == nil {
		return 0
	}
	n := 0
	for _, list := range p.Cookies {
		n += len(list)
	}
	return n
}

func buildScopedCookiePayload(src *cloudcookie.SlotDataPayload, cookies []cloudcookie.SerializedCookie) *cloudcookie.SlotDataPayload {
	out := &cloudcookie.SlotDataPayload{
		Cookies: make(map[string][]cloudcookie.SerializedCookie),
	}
	if src != nil {
		out.SchemaVersion = src.SchemaVersion
		out.Slot = src.Slot
		out.InstanceName = src.InstanceName
		out.UpdatedAt = src.UpdatedAt
		out.Meta = src.Meta
	}
	type cookieKey struct {
		normDomain string
		name       string
		domain     string
		path       string
	}
	seen := make(map[cookieKey]struct{}, len(cookies))
	count := 0
	for _, c := range cookies {
		norm := cloudcookie.NormalizeDomain(c.Domain)
		k := cookieKey{
			normDomain: norm,
			name:       c.Name,
			domain:     c.Domain,
			path:       c.Path,
		}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		out.Cookies[norm] = append(out.Cookies[norm], c)
		count++
	}
	out.CookieCount = count
	out.DomainCount = len(out.Cookies)
	return out
}

func (r *Runner) saveTaskCookieCache(taskID int64, cookieSourceID int64, payload *cloudcookie.SlotDataPayload, matched []cloudcookie.SerializedCookie) {
	if taskID <= 0 || cookieSourceID <= 0 || payload == nil {
		return
	}
	scoped := buildScopedCookiePayload(payload, matched)
	b, err := json.Marshal(scoped)
	if err != nil {
		return
	}
	_ = r.store.SetTaskCookieCache(taskID, cookieSourceID, string(b))
}

func (r *Runner) resolveCookies(ctx context.Context, task store.Task, rawURL string, profile store.Profile) (resolvedCookies, error) {
	csID := profile.DefaultCookieSourceID
	if csID == nil || *csID <= 0 {
		return resolvedCookies{}, nil
	}

	cs, err := r.store.GetCookieSource(*csID)
	if err != nil {
		return resolvedCookies{}, err
	}

	switch cs.Type {
	case "none":
		return resolvedCookies{}, nil
	case "cookie_store":
		entries, err := r.store.ListCookieStoreEntries(cs.ID)
		if err != nil {
			return resolvedCookies{}, err
		}
		if len(entries) == 0 {
			return resolvedCookies{}, nil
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
		matched, err := cloudcookie.MatchCookiesForURL(payload, rawURL)
		if err != nil {
			return resolvedCookies{}, err
		}
		return resolvedCookies{
			Header:  cloudcookie.FormatCookieHeader(matched),
			Count:   len(matched),
			Matched: matched,
		}, nil
	case "cloudcookie":
		payload, fromCache, err := r.loadCloudCookiePayloadWithCache(ctx, task, cs, rawURL)
		if err != nil {
			return resolvedCookies{}, err
		}
		var matched []cloudcookie.SerializedCookie
		if fromCache {
			matched, err = cloudcookie.MatchCookiesForURLIgnoreExpiration(payload, rawURL)
		} else {
			matched, err = cloudcookie.MatchCookiesForURL(payload, rawURL)
		}
		if err != nil {
			return resolvedCookies{}, err
		}
		return resolvedCookies{
			Header:           cloudcookie.FormatCookieHeader(matched),
			Count:            len(matched),
			Matched:          matched,
			IsCloudCookie:    true,
			CookieSourceID:   cs.ID,
			CookieSourceSlot: cs.Slot,
			FromCache:        fromCache,
			Payload:          payload,
		}, nil
	default:
		return resolvedCookies{}, fmt.Errorf("unsupported cookie source type %q", cs.Type)
	}
}

func applyBrowserHeaders(req *http.Request, preset tlsPreset, profile store.Profile, task store.Task, cookieHeader string) {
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
	req.Header.Set("upgrade-insecure-requests", "1")
	req.Header.Set("user-agent", ua)
	req.Header.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("sec-fetch-site", "none")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-user", "?1")
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("accept-language", acceptLang)

	if parsed, err := url.Parse(task.URL); err == nil && parsed.Host != "" {
		req.Header.Set("host", parsed.Host)
	}
	if cookieHeader != "" {
		req.Header.Set("cookie", cookieHeader)
	}

	// Profile custom headers
	for k, v := range profile.CustomHeaders {
		if cleanKey := sanitizeHTTPHeaderText(k); cleanKey != "" {
			req.Header.Set(cleanKey, sanitizeHTTPHeaderText(v))
		}
	}
	// Task-level header overrides
	for k, v := range task.Headers {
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
		"upgrade-insecure-requests",
		"user-agent",
		"accept",
		"sec-fetch-site",
		"sec-fetch-mode",
		"sec-fetch-user",
		"sec-fetch-dest",
		"accept-encoding",
		"accept-language",
		"cookie",
	}
}

// sanitizeHTTPHeaderText strips CR, LF, and NUL characters and trims whitespace
// so Go's HTTP client does not reject header values imported from templates or extracted dynamically.
func sanitizeHTTPHeaderText(s string) string {
	s = strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(s)
	return strings.TrimSpace(s)
}

func formatHeaders(h http.Header) string {
	var b strings.Builder
	for k, vals := range h {
		for _, v := range vals {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func evaluateResponse(statusCode int, body string, task store.Task) (bool, string) {
	return evaluateResponseWithAssertion(statusCode, "", body, task, nil)
}

func evaluateResponseWithAssertion(statusCode int, headersText string, body string, _ store.Task, assertion *store.Assertion) (bool, string) {
	if assertion != nil {
		if strings.TrimSpace(assertion.StatusCodes) != "" && !statusMatches(statusCode, assertion.StatusCodes) {
			return false, fmt.Sprintf("assertion %q: unexpected HTTP status %d (expected %s)", assertion.Name, statusCode, assertion.StatusCodes)
		}
		if reStr := strings.TrimSpace(assertion.BodyRegex); reStr != "" {
			re, err := regexp.Compile(reStr)
			if err != nil {
				return false, fmt.Sprintf("assertion %q: invalid body_regex: %v", assertion.Name, err)
			}
			if !re.MatchString(body) {
				return false, fmt.Sprintf("assertion %q: body did not match %q", assertion.Name, reStr)
			}
		}
		if reStr := strings.TrimSpace(assertion.BodyNotRegex); reStr != "" {
			re, err := regexp.Compile(reStr)
			if err != nil {
				return false, fmt.Sprintf("assertion %q: invalid body_not_regex: %v", assertion.Name, err)
			}
			if re.MatchString(body) {
				return false, fmt.Sprintf("assertion %q: body matched forbidden pattern %q", assertion.Name, reStr)
			}
		}
		if reStr := strings.TrimSpace(assertion.HeaderRegex); reStr != "" {
			re, err := regexp.Compile(reStr)
			if err != nil {
				return false, fmt.Sprintf("assertion %q: invalid header_regex: %v", assertion.Name, err)
			}
			if !re.MatchString(headersText) {
				return false, fmt.Sprintf("assertion %q: headers did not match %q", assertion.Name, reStr)
			}
		}
	} else if !statusMatches(statusCode, "200-299") {
		return false, fmt.Sprintf("unexpected HTTP status %d (expected 200-299)", statusCode)
	}
	return true, fmt.Sprintf("HTTP %d OK", statusCode)
}

func statusMatches(code int, spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return code >= 200 && code <= 299
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 == nil && err2 == nil && code >= lo && code <= hi {
				return true
			}
		} else if exact, err := strconv.Atoi(part); err == nil && code == exact {
			return true
		}
	}
	return false
}

func truncateSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "...(truncated)"
}

func substituteTaskVars(task store.Task, profile store.Profile, envVars map[string]string) (store.Task, store.Profile, error) {
	mapping := func(key string) (string, bool) {
		if envVars == nil {
			return "", false
		}
		val, ok := envVars[key]
		return val, ok
	}

	var err error
	if task.Body, err = envsubst.Eval(task.Body, mapping); err != nil {
		return task, profile, fmt.Errorf("body: %w", err)
	}
	if task.Headers, err = evalStringMap(task.Headers, mapping, "header"); err != nil {
		return task, profile, err
	}
	if profile.CustomHeaders, err = evalStringMap(profile.CustomHeaders, mapping, "profile header"); err != nil {
		return task, profile, err
	}
	return task, profile, nil
}

func evalStringMap(m map[string]string, mapping func(string) (string, bool), prefix string) (map[string]string, error) {
	if len(m) == 0 {
		return m, nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		rv, err := envsubst.Eval(v, mapping)
		if err != nil {
			return nil, fmt.Errorf("%s %q: %w", prefix, k, err)
		}
		out[k] = rv
	}
	return out, nil
}

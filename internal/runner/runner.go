package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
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
	FullVersion string `json:"full_version"`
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
			Label:       "Latest Built-in Chrome (Windows 11 x86_64) [Chrome 158]",
			ChromeMajor: "158",
			FullVersion: "158.0.8127.108",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_154,
	},
	{
		Info: TLSProfileInfo{
			ID:          "chrome_158",
			Label:       "Chrome 158 (Windows 11 x86_64)",
			ChromeMajor: "158",
			FullVersion: "158.0.8127.108",
			DefaultUA:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36",
		},
		Profile: profiles.Chrome_154,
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

var ErrTaskAlreadyQueued = errors.New("task is already queued for execution")

type QueueStatus struct {
	Pending int `json:"pending"`
	Running int `json:"running"`
}

type taskConcurrencyClass uint8

const (
	concurrencyClassStandard taskConcurrencyClass = iota
	concurrencyClassBrowser
	concurrencyClassBun
)

type queuedWaiter struct {
	taskID   int64
	class    taskConcurrencyClass
	readyCh  chan struct{}
	canceled bool
}

const cloudCookieClientCacheTTL = 30 * time.Second

type cloudCookieClientCacheKey struct {
	serverURL string
	clientID  string
}

type Runner struct {
	store           *store.Store
	notifier        *notify.TelegramNotifier
	dataDir         string
	detectedBunPath string

	mu         sync.Mutex
	nextRunID  uint64
	activeRuns map[int64]map[uint64]context.CancelFunc

	ccMu               sync.Mutex
	cloudCookieClients map[cloudCookieClientCacheKey]*cloudcookie.Client

	queueMu               sync.Mutex
	maxConcurrency        int
	maxBrowserConcurrency int
	maxBunConcurrency     int
	runningCount          int
	runningBrowserCount   int
	runningBunCount       int
	waitQueue             []*queuedWaiter
	queuedTasks           map[int64]*queuedWaiter
}

func NewRunner(st *store.Store, notifier *notify.TelegramNotifier) *Runner {
	maxConc := store.DefaultMaxConcurrentTasks
	maxBrowserConc := store.DefaultMaxConcurrentBrowserTasks
	maxBunConc := store.DefaultMaxConcurrentBunTasks
	if st != nil {
		if cfg, err := st.GetSettings(); err == nil {
			if cfg.MaxConcurrentTasks > 0 {
				maxConc = cfg.MaxConcurrentTasks
			}
			if cfg.MaxConcurrentBrowserTasks > 0 {
				maxBrowserConc = cfg.MaxConcurrentBrowserTasks
			}
			if cfg.MaxConcurrentBunTasks > 0 {
				maxBunConc = cfg.MaxConcurrentBunTasks
			}
		}
	}
	return &Runner{
		store:                 st,
		notifier:              notifier,
		activeRuns:            make(map[int64]map[uint64]context.CancelFunc),
		cloudCookieClients:    make(map[cloudCookieClientCacheKey]*cloudcookie.Client),
		maxConcurrency:        maxConc,
		maxBrowserConcurrency: maxBrowserConc,
		maxBunConcurrency:     maxBunConc,
		queuedTasks:           make(map[int64]*queuedWaiter),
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

func (r *Runner) screenshotsDir() string {
	baseDir := strings.TrimSpace(r.DataDir())
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	return filepath.Join(baseDir, "screenshots")
}

// ScreenshotFilePath returns the safe on-disk path for a stored screenshot filename.
func (r *Runner) ScreenshotFilePath(filename string) string {
	clean := filepath.Base(strings.TrimSpace(filename))
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return ""
	}
	return filepath.Join(r.screenshotsDir(), clean)
}

// DeleteScreenshots removes stored screenshot files from disk.
func (r *Runner) DeleteScreenshots(files []string) {
	for _, f := range files {
		if p := r.ScreenshotFilePath(f); p != "" {
			_ = os.Remove(p)
		}
	}
}

func (r *Runner) saveScreenshot(taskID int64, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	dir := r.screenshotsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	filename := fmt.Sprintf("task_%d_%d.png", taskID, time.Now().UnixNano())
	if err := os.WriteFile(filepath.Join(dir, filename), data, 0o644); err != nil {
		return ""
	}
	return filename
}

// SetDetectedBunPath stores the system-detected bun binary path in memory.
func (r *Runner) SetDetectedBunPath(path string) {
	r.mu.Lock()
	r.detectedBunPath = strings.TrimSpace(path)
	r.mu.Unlock()
}

// DetectedBunPath returns the in-memory system-detected bun binary path.
func (r *Runner) DetectedBunPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.detectedBunPath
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
	BypassQueue    bool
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

// SetMaxConcurrency updates the global maximum concurrent tasks allowed in the queue.
func (r *Runner) SetMaxConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	r.queueMu.Lock()
	r.maxConcurrency = n
	r.dispatchNextLocked()
	r.queueMu.Unlock()
}

// SetMaxBrowserConcurrency updates the maximum concurrent real_browser tasks allowed in the queue.
func (r *Runner) SetMaxBrowserConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	r.queueMu.Lock()
	r.maxBrowserConcurrency = n
	r.dispatchNextLocked()
	r.queueMu.Unlock()
}

// SetMaxBunConcurrency updates the maximum concurrent full_runtime Bun JS tasks allowed in the queue.
func (r *Runner) SetMaxBunConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	r.queueMu.Lock()
	r.maxBunConcurrency = n
	r.dispatchNextLocked()
	r.queueMu.Unlock()
}

// SetConcurrencyLimits updates global, real_browser, and full_runtime Bun concurrency limits atomically.
func (r *Runner) SetConcurrencyLimits(global, browser, bun int) {
	if global < 1 {
		global = 1
	}
	if browser < 1 {
		browser = 1
	}
	if bun < 1 {
		bun = 1
	}
	r.queueMu.Lock()
	r.maxConcurrency = global
	r.maxBrowserConcurrency = browser
	r.maxBunConcurrency = bun
	r.dispatchNextLocked()
	r.queueMu.Unlock()
}

// MaxConcurrency returns the current global maximum concurrent tasks setting.
func (r *Runner) MaxConcurrency() int {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	if r.maxConcurrency < 1 {
		return store.DefaultMaxConcurrentTasks
	}
	return r.maxConcurrency
}

// MaxBrowserConcurrency returns the current maximum concurrent real_browser tasks setting.
func (r *Runner) MaxBrowserConcurrency() int {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	if r.maxBrowserConcurrency < 1 {
		return store.DefaultMaxConcurrentBrowserTasks
	}
	return r.maxBrowserConcurrency
}

// MaxBunConcurrency returns the current maximum concurrent full_runtime Bun JS tasks setting.
func (r *Runner) MaxBunConcurrency() int {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	if r.maxBunConcurrency < 1 {
		return store.DefaultMaxConcurrentBunTasks
	}
	return r.maxBunConcurrency
}

// IsQueued reports whether taskID is currently waiting in the global execution queue.
func (r *Runner) IsQueued(taskID int64) bool {
	if taskID <= 0 {
		return false
	}
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	_, ok := r.queuedTasks[taskID]
	return ok
}

// QueueStatus returns the number of tasks waiting in queue and currently running.
func (r *Runner) QueueStatus() QueueStatus {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	return QueueStatus{
		Pending: len(r.waitQueue),
		Running: r.runningCount,
	}
}

func (r *Runner) ensureQueueInitLocked() {
	if r.maxConcurrency < 1 {
		r.maxConcurrency = store.DefaultMaxConcurrentTasks
	}
	if r.maxBrowserConcurrency < 1 {
		r.maxBrowserConcurrency = store.DefaultMaxConcurrentBrowserTasks
	}
	if r.maxBunConcurrency < 1 {
		r.maxBunConcurrency = store.DefaultMaxConcurrentBunTasks
	}
	if r.queuedTasks == nil {
		r.queuedTasks = make(map[int64]*queuedWaiter)
	}
}

func (r *Runner) resolveTaskConcurrencyClass(taskID int64) taskConcurrencyClass {
	if r.store == nil || taskID <= 0 {
		return concurrencyClassStandard
	}
	task, err := r.store.GetTask(taskID)
	if err != nil {
		return concurrencyClassStandard
	}
	realBrowser := task.RealBrowser
	fullRuntime := task.FullRuntime
	if task.TemplateID != nil && *task.TemplateID > 0 {
		if tpl, tplErr := r.store.GetTemplate(*task.TemplateID); tplErr == nil {
			if tpl.Type == "url" {
				realBrowser = true
			} else if tpl.FullRuntime {
				fullRuntime = true
			}
		}
	}
	if task.TaskType == "js" {
		if fullRuntime {
			return concurrencyClassBun
		}
		return concurrencyClassStandard
	}
	if realBrowser {
		return concurrencyClassBrowser
	}
	return concurrencyClassStandard
}

func (r *Runner) canStartClassLocked(class taskConcurrencyClass) bool {
	if r.runningCount >= r.maxConcurrency {
		return false
	}
	switch class {
	case concurrencyClassBrowser:
		return r.runningBrowserCount < r.maxBrowserConcurrency
	case concurrencyClassBun:
		return r.runningBunCount < r.maxBunConcurrency
	default:
		return true
	}
}

func (r *Runner) incrementRunningLocked(class taskConcurrencyClass) {
	r.runningCount++
	switch class {
	case concurrencyClassBrowser:
		r.runningBrowserCount++
	case concurrencyClassBun:
		r.runningBunCount++
	}
}

func (r *Runner) decrementRunningLocked(class taskConcurrencyClass) {
	if r.runningCount > 0 {
		r.runningCount--
	}
	switch class {
	case concurrencyClassBrowser:
		if r.runningBrowserCount > 0 {
			r.runningBrowserCount--
		}
	case concurrencyClassBun:
		if r.runningBunCount > 0 {
			r.runningBunCount--
		}
	}
}

func (r *Runner) dispatchNextLocked() {
	r.ensureQueueInitLocked()
	if len(r.waitQueue) == 0 {
		return
	}
	kept := r.waitQueue[:0]
	for _, w := range r.waitQueue {
		if w.canceled {
			continue
		}
		if r.canStartClassLocked(w.class) {
			delete(r.queuedTasks, w.taskID)
			r.incrementRunningLocked(w.class)
			close(w.readyCh)
			continue
		}
		kept = append(kept, w)
	}
	r.waitQueue = kept
}

func (r *Runner) removeWaiterLocked(target *queuedWaiter) {
	for i, w := range r.waitQueue {
		if w == target {
			r.waitQueue = append(r.waitQueue[:i], r.waitQueue[i+1:]...)
			return
		}
	}
}

func (r *Runner) releaseSlot(class taskConcurrencyClass) {
	r.queueMu.Lock()
	r.decrementRunningLocked(class)
	r.dispatchNextLocked()
	r.queueMu.Unlock()
}

func (r *Runner) releaseSlotForClass(class taskConcurrencyClass) func() {
	return func() {
		r.releaseSlot(class)
	}
}

func (r *Runner) waitForSlot(ctx context.Context, taskID int64, w *queuedWaiter) (func(), error) {
	select {
	case <-w.readyCh:
		return r.releaseSlotForClass(w.class), nil
	case <-ctx.Done():
		r.queueMu.Lock()
		select {
		case <-w.readyCh:
			r.queueMu.Unlock()
			r.releaseSlot(w.class)
			return nil, ctx.Err()
		default:
		}
		w.canceled = true
		if cur, ok := r.queuedTasks[taskID]; ok && cur == w {
			delete(r.queuedTasks, taskID)
		}
		r.removeWaiterLocked(w)
		r.queueMu.Unlock()
		return nil, ctx.Err()
	}
}

func (r *Runner) acquireSlot(ctx context.Context, taskID int64) (func(), error) {
	class := r.resolveTaskConcurrencyClass(taskID)

	r.queueMu.Lock()
	r.ensureQueueInitLocked()
	if _, exists := r.queuedTasks[taskID]; exists {
		r.queueMu.Unlock()
		return nil, ErrTaskAlreadyQueued
	}
	if r.canStartClassLocked(class) {
		r.incrementRunningLocked(class)
		r.queueMu.Unlock()
		return r.releaseSlotForClass(class), nil
	}
	w := &queuedWaiter{
		taskID:  taskID,
		class:   class,
		readyCh: make(chan struct{}),
	}
	r.waitQueue = append(r.waitQueue, w)
	r.queuedTasks[taskID] = w
	r.queueMu.Unlock()

	return r.waitForSlot(ctx, taskID, w)
}

// EnqueueBatch enqueues multiple task IDs into the global queue for asynchronous manual execution.
// Duplicate IDs or tasks already waiting in the global queue are skipped.
func (r *Runner) EnqueueBatch(ids []int64, debug bool) (int, QueueStatus) {
	classes := make(map[int64]taskConcurrencyClass, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, seen := classes[id]; !seen {
			classes[id] = r.resolveTaskConcurrencyClass(id)
		}
	}

	r.queueMu.Lock()
	r.ensureQueueInitLocked()

	queued := 0
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, exists := r.queuedTasks[id]; exists {
			continue
		}
		class := classes[id]
		runCtx, runCancel := r.registerActiveRun(context.Background(), id)
		if r.canStartClassLocked(class) {
			r.incrementRunningLocked(class)
			queued++
			go func(taskID int64, taskClass taskConcurrencyClass, ctx context.Context, cancel context.CancelFunc) {
				defer cancel()
				defer r.releaseSlot(taskClass)
				_, _ = r.runTaskDirect(ctx, taskID, "manual", RunOptions{Debug: debug})
			}(id, class, runCtx, runCancel)
			continue
		}
		w := &queuedWaiter{
			taskID:  id,
			class:   class,
			readyCh: make(chan struct{}),
		}
		r.waitQueue = append(r.waitQueue, w)
		r.queuedTasks[id] = w
		queued++
		go func(taskID int64, ctx context.Context, cancel context.CancelFunc, waiter *queuedWaiter) {
			defer cancel()
			release, err := r.waitForSlot(ctx, taskID, waiter)
			if err != nil {
				return
			}
			defer release()
			_, _ = r.runTaskDirect(ctx, taskID, "manual", RunOptions{Debug: debug})
		}(id, runCtx, runCancel, w)
	}

	status := QueueStatus{
		Pending: len(r.waitQueue),
		Running: r.runningCount,
	}
	r.queueMu.Unlock()
	return queued, status
}

func (r *Runner) RunTaskWithConfig(ctx context.Context, taskID int64, triggeredBy string, opts RunOptions) (store.TaskLog, error) {
	runCtx, runCancel := r.registerActiveRun(ctx, taskID)
	defer runCancel()

	if !opts.BypassQueue {
		release, err := r.acquireSlot(runCtx, taskID)
		if err != nil {
			return store.TaskLog{}, err
		}
		defer release()
	}

	return r.runTaskDirect(runCtx, taskID, triggeredBy, opts)
}

func (r *Runner) runTaskDirect(ctx context.Context, taskID int64, triggeredBy string, opts RunOptions) (store.TaskLog, error) {
	started := time.Now()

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

	var (
		cookieRes      resolvedCookies
		screenshotData []byte
	)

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

		if oldScreenshots, clearErr := r.store.ClearTaskLogScreenshots(task.ID); clearErr == nil {
			r.DeleteScreenshots(oldScreenshots)
		}
		if len(screenshotData) > 0 {
			logEntry.Screenshot = r.saveScreenshot(task.ID, screenshotData)
			logEntry.HasScreenshot = logEntry.Screenshot != ""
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

	if task.TemplateID != nil && *task.TemplateID > 0 {
		tpl, err := r.store.GetTemplate(*task.TemplateID)
		if err != nil {
			return finalize("failed", 0, 0, fmt.Sprintf("load template %d: %v", *task.TemplateID, err), "", "")
		}
		resolvedTask.Script = tpl.Script
		if tpl.Type == "url" {
			resolvedTask.RealBrowser = true
		} else if tpl.FullRuntime {
			resolvedTask.FullRuntime = true
		}
	}

	if task.TaskType == "js" {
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
		statusCode       int
		headersText      string
		respText         string
		snippet          string
		debugLog         string
		scriptEval       *jsReturnEval
		scriptResultJSON string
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
		statusCode, headersText, respText, scriptEval, scriptResultJSON, debugLog, screenshotData, err = r.runRealBrowserTask(ctx, cdpURL, resolvedTask, resolvedProfile, cookieRes, envVars, debugEnabled)
		if scriptResultJSON != "" {
			if respText != "" {
				snippet = truncateSnippet("[Script Result]\n"+scriptResultJSON+"\n\n[Response]\n"+respText, 1000)
			} else {
				snippet = truncateSnippet("[Script Result]\n"+scriptResultJSON, 1000)
			}
		} else {
			snippet = truncateSnippet(respText, 1000)
		}
		if err != nil {
			return finalize("failed", statusCode, cookiesUsed, err.Error(), snippet, debugLog)
		}
		if scriptEval != nil && !scriptEval.Success {
			if task.CacheCookie && cookieRes.IsCloudCookie {
				_ = r.store.MarkTaskCookieCacheStale(task.ID)
			}
			return finalize("failed", statusCode, cookiesUsed, scriptEval.Message, snippet, debugLog)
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
		respBytes, err := readDecompressedResponseBody(resp, readLimit)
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
	scriptHandledCookies := scriptEval != nil && (scriptEval.UpdateCookies || scriptEval.ClearCookies)
	if !scriptHandledCookies && task.CacheCookie && cookieRes.IsCloudCookie && cookieRes.Payload != nil {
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

func selectBestSlotForURL(ctx context.Context, cc *cloudcookie.Client, slots []cloudcookie.SlotSummary, targetURL string, baseDomainMatch bool) (*cloudcookie.SlotDataPayload, error) {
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
			payload, _, err := cc.GetSlotData(ctx, summary.Slot, false)
			if err != nil {
				results[idx] = slotFetchResult{err: err}
				return
			}
			if payload.Slot == 0 {
				payload.Slot = summary.Slot
			}
			score := cloudcookie.ScoreSlotCookiesForURL(payload, targetURL, summary.UpdatedAt)
			if baseDomainMatch {
				score = cloudcookie.ScoreSlotCookiesForBaseDomain(payload, targetURL, summary.UpdatedAt)
			}
			results[idx] = slotFetchResult{
				payload: payload,
				score:   score,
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

func (r *Runner) getOrCreateCloudCookieClient(cs store.CookieSource) (*cloudcookie.Client, error) {
	serverURL := strings.TrimRight(strings.TrimSpace(cs.ServerURL), "/")
	if serverURL == "" {
		return nil, errors.New("server_url is required")
	}
	clientID, err := cloudcookie.DeriveClientID(cs.E2EKey)
	if err != nil {
		return nil, err
	}
	key := cloudCookieClientCacheKey{
		serverURL: serverURL,
		clientID:  clientID,
	}

	r.ccMu.Lock()
	defer r.ccMu.Unlock()
	if r.cloudCookieClients != nil {
		if cc, ok := r.cloudCookieClients[key]; ok {
			return cc, nil
		}
	}

	cc, err := cloudcookie.NewClient(cloudcookie.Config{
		ServerURL: serverURL,
		E2EKey:    cs.E2EKey,
		CacheTTL:  cloudCookieClientCacheTTL,
	})
	if err != nil {
		return nil, err
	}
	if r.cloudCookieClients == nil {
		r.cloudCookieClients = make(map[cloudCookieClientCacheKey]*cloudcookie.Client)
	}
	r.cloudCookieClients[key] = cc
	return cc, nil
}

func (r *Runner) resetCloudCookieClientCache() {
	r.ccMu.Lock()
	r.cloudCookieClients = make(map[cloudCookieClientCacheKey]*cloudcookie.Client)
	r.ccMu.Unlock()
}

func (r *Runner) loadCloudCookiePayloadWithCache(ctx context.Context, task store.Task, cs store.CookieSource, targetURL string, baseDomainMatch bool) (*cloudcookie.SlotDataPayload, bool, error) {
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

		cc, err := r.getOrCreateCloudCookieClient(cs)
		if err != nil {
			return nil, false, err
		}
		slots, err := cc.ListSlots(ctx, false)
		if err != nil {
			return nil, false, err
		}
		if len(slots) == 0 {
			return nil, false, fmt.Errorf("no active cookie slots found in CloudCookie")
		}

		// Initial run (no remembered slot yet): pick the slot with the newest matching cookies for targetURL.
		if lastSlot == 0 {
			payload, err := selectBestSlotForURL(ctx, cc, slots, targetURL, baseDomainMatch)
			if err != nil {
				return nil, false, err
			}
			return payload, false, nil
		}

		chosenSlot := selectCloudCookieSlot(slots, lastSlot, rotate)
		payload, _, err := cc.GetSlotData(ctx, chosenSlot, false)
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
		cc, err := r.getOrCreateCloudCookieClient(cs)
		if err != nil {
			return nil, false, err
		}
		slots, err := cc.ListSlots(ctx, false)
		if err != nil {
			return nil, false, err
		}
		payload, err := selectBestSlotForURL(ctx, cc, slots, targetURL, baseDomainMatch)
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
	cc, err := r.getOrCreateCloudCookieClient(cs)
	if err != nil {
		return nil, false, err
	}
	slotID, err := cc.ResolveSlot(ctx, &defaultSlot, false)
	if err != nil {
		return nil, false, err
	}
	payload, _, err := cc.GetSlotData(ctx, slotID, false)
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
		if len(src.LocalStorage) > 0 {
			out.LocalStorage = mergeLocalStorageMaps(src.LocalStorage, nil)
		}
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

func matchResolvedCookies(payload *cloudcookie.SlotDataPayload, rawURL string, baseDomainOnly, ignoreExpiration bool) ([]cloudcookie.SerializedCookie, error) {
	if baseDomainOnly {
		if ignoreExpiration {
			return cloudcookie.MatchCookiesForBaseDomainIgnoreExpiration(payload, rawURL)
		}
		return cloudcookie.MatchCookiesForBaseDomain(payload, rawURL)
	}
	if ignoreExpiration {
		return cloudcookie.MatchCookiesForURLIgnoreExpiration(payload, rawURL)
	}
	return cloudcookie.MatchCookiesForURL(payload, rawURL)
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
		matched, err := matchResolvedCookies(payload, rawURL, task.RealBrowser, false)
		if err != nil {
			return resolvedCookies{}, err
		}
		return resolvedCookies{
			Header:  cloudcookie.FormatCookieHeader(matched),
			Count:   len(matched),
			Matched: matched,
		}, nil
	case "cloudcookie":
		payload, fromCache, err := r.loadCloudCookiePayloadWithCache(ctx, task, cs, rawURL, task.RealBrowser)
		if err != nil {
			return resolvedCookies{}, err
		}
		matched, err := matchResolvedCookies(payload, rawURL, task.RealBrowser, fromCache)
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

// chromeHeaderOrder defines the wire header order for Windows 11 x86_64 Chrome en-US.
var chromeHeaderOrder = []string{
	"content-type",
	"content-length",
	"host",
	"connection",
	"cache-control",
	"device-memory",
	"dpr",
	"viewport-width",
	"rtt",
	"downlink",
	"ect",
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-full-version",
	"sec-ch-ua-arch",
	"sec-ch-ua-platform",
	"sec-ch-ua-platform-version",
	"sec-ch-ua-model",
	"sec-ch-prefers-color-scheme",
	"sec-ch-prefers-reduced-motion",
	"dnt",
	"upgrade-insecure-requests",
	"user-agent",
	"accept",
	"sec-fetch-site",
	"sec-fetch-mode",
	"sec-fetch-user",
	"sec-fetch-dest",
	"referer",
	"accept-encoding",
	"accept-language",
	"priority",
	"cookie",
}

func applyCommonChromeHeaders(req *http.Request, preset tlsPreset, profile store.Profile, targetURL string, cookieHeader string) {
	ua := strings.TrimSpace(profile.UserAgent)
	if ua == "" {
		ua = preset.Info.DefaultUA
	}
	acceptLang := strings.TrimSpace(profile.AcceptLanguage)
	if acceptLang == "" {
		acceptLang = "en-US,en;q=0.9"
	}

	major := preset.Info.ChromeMajor
	fullVer := preset.Info.FullVersion
	if fullVer == "" {
		fullVer = major + ".0.0.0"
	}
	secCHUA := fmt.Sprintf(`"Chromium";v="%s", "Not.A/Brand";v="24", "Google Chrome";v="%s"`, major, major)

	if parsed, err := url.Parse(targetURL); err == nil && parsed.Host != "" {
		req.Header.Set("host", parsed.Host)
	}
	req.Header.Set("sec-ch-ua", secCHUA)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-full-version", fmt.Sprintf(`"%s"`, fullVer))
	req.Header.Set("sec-ch-ua-arch", `"x86"`)
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-ch-ua-platform-version", `"15.0.0"`)
	req.Header.Set("sec-ch-ua-model", `""`)
	req.Header.Set("sec-ch-prefers-color-scheme", "light")
	req.Header.Set("sec-ch-prefers-reduced-motion", "reduce")
	req.Header.Set("user-agent", ua)
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("accept-language", acceptLang)

	if cookieHeader != "" {
		req.Header.Set("cookie", cookieHeader)
	}
}

func applyBrowserHeaders(req *http.Request, preset tlsPreset, profile store.Profile, task store.Task, cookieHeader string) {
	applyCommonChromeHeaders(req, preset, profile, task.URL, cookieHeader)

	req.Header.Set("upgrade-insecure-requests", "1")
	req.Header.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/jxl,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("sec-fetch-site", "none")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-user", "?1")
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("priority", "u=0, i")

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

	req.Header[http.HeaderOrderKey] = append([]string(nil), chromeHeaderOrder...)
}

// readDecompressedResponseBody transparently decompresses gzip, deflate, br, and zstd
// responses when tls-client did not already decompress them.
func readDecompressedResponseBody(resp *http.Response, limit int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	var reader io.ReadCloser = resp.Body
	if !resp.Uncompressed {
		reader = http.DecompressBody(resp)
		if reader != resp.Body {
			defer reader.Close()
		}
	}
	if limit > 0 {
		return io.ReadAll(io.LimitReader(reader, limit))
	}
	return io.ReadAll(reader)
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

// ProxyTestResult holds the outcome of testing a profile's proxy URL.
type ProxyTestResult struct {
	OK         bool   `json:"ok"`
	IP         string `json:"ip,omitempty"`
	Location   string `json:"location,omitempty"`
	LatencyMs  int64  `json:"latency_ms"`
	StatusCode int    `json:"status_code"`
	TargetURL  string `json:"target_url"`
}

// TestProxy verifies proxy connectivity using tls-client (matching HTTP/JS task execution).
func TestProxy(ctx context.Context, proxyURL, tlsProfile, targetURL string) (ProxyTestResult, error) {
	trimmedProxy := strings.TrimSpace(proxyURL)
	if trimmedProxy == "" {
		return ProxyTestResult{}, fmt.Errorf("proxy_url is required")
	}
	target := strings.TrimSpace(targetURL)
	if target == "" {
		target = "https://cloudflare.com/cdn-cgi/trace"
	}

	preset := lookupTLSPreset(tlsProfile)
	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(10),
		tls_client.WithClientProfile(preset.Profile),
		tls_client.WithProxyUrl(trimmedProxy),
	}
	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return ProxyTestResult{}, fmt.Errorf("invalid proxy or tls client error: %w", err)
	}

	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(testCtx, http.MethodGet, target, nil)
	if err != nil {
		return ProxyTestResult{}, fmt.Errorf("invalid test target url: %w", err)
	}
	req.Header.Set("User-Agent", preset.Info.DefaultUA)

	start := time.Now()
	resp, err := client.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return ProxyTestResult{}, fmt.Errorf("proxy request failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := readDecompressedResponseBody(resp, 16*1024)
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return ProxyTestResult{}, fmt.Errorf("proxy returned HTTP %d", resp.StatusCode)
	}

	ip, loc := parseTraceInfo(string(bodyBytes))
	return ProxyTestResult{
		OK:         true,
		IP:         ip,
		Location:   loc,
		LatencyMs:  latencyMs,
		StatusCode: resp.StatusCode,
		TargetURL:  target,
	}, nil
}

func parseTraceInfo(body string) (ip, loc string) {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ip=") {
			ip = strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		} else if strings.HasPrefix(line, "loc=") {
			loc = strings.TrimSpace(strings.TrimPrefix(line, "loc="))
		}
	}
	return ip, loc
}

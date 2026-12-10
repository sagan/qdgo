package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"

	"github.com/sagan/qdgo/internal/cloudcookie"
	"github.com/sagan/qdgo/internal/store"
)

func TestEvaluateResponse(t *testing.T) {
	ok, _ := evaluateResponse(200, "ok", store.Task{})
	if !ok {
		t.Fatal("expected 200 to pass by default")
	}
	ok, _ = evaluateResponse(500, "err", store.Task{})
	if ok {
		t.Fatal("expected 500 to fail by default")
	}

	assertion := &store.Assertion{
		Name:         "JSON OK",
		StatusCodes:  "200,302",
		BodyRegex:    `"ok"\s*:\s*true`,
		BodyNotRegex: `"error"\s*:`,
	}
	ok, _ = evaluateResponseWithAssertion(200, "", `{"ok": true}`, store.Task{}, assertion)
	if !ok {
		t.Fatal("expected assertion regex to pass")
	}
	ok, _ = evaluateResponseWithAssertion(302, "", `{"ok": true}`, store.Task{}, assertion)
	if !ok {
		t.Fatal("expected 302 with matching body to pass")
	}
	ok, _ = evaluateResponseWithAssertion(200, "", `{"ok": true, "error": "expired"}`, store.Task{}, assertion)
	if ok {
		t.Fatal("expected body_not_regex to fail")
	}
}

func TestAvailableTLSProfiles(t *testing.T) {
	profiles := AvailableTLSProfiles()
	if len(profiles) != 2 {
		t.Fatalf("expected 2 TLS profiles (latest + chrome_158), got %d: %+v", len(profiles), profiles)
	}
	if profiles[0].ID != "latest" || profiles[0].ChromeMajor != "158" {
		t.Fatalf("unexpected default TLS profile: %+v", profiles[0])
	}
	if profiles[1].ID != "chrome_158" || profiles[1].ChromeMajor != "158" {
		t.Fatalf("unexpected Chrome 158 TLS profile: %+v", profiles[1])
	}
	if profiles[1].Label != "Chrome 158 (Windows 11 x86_64)" {
		t.Fatalf("unexpected TLS profile label: %q", profiles[1].Label)
	}
}

func TestApplyBrowserHeadersWin11Chrome(t *testing.T) {
	req, err := fhttp.NewRequest(fhttp.MethodGet, "https://example.com/checkin", nil)
	if err != nil {
		t.Fatal(err)
	}
	preset := lookupTLSPreset("chrome_158")
	profile := store.Profile{
		TLSProfile:     "chrome_158",
		AcceptLanguage: "en-US,en;q=0.9",
	}
	task := store.Task{
		URL: "https://example.com/checkin",
	}
	applyBrowserHeaders(req, preset, profile, task, "sid=abc")

	ua := req.Header.Get("user-agent")
	if !strings.Contains(ua, "Windows NT 10.0; Win64; x64") || !strings.Contains(ua, "Chrome/158.0.0.0") {
		t.Fatalf("unexpected default UA: %q", ua)
	}
	checks := map[string]string{
		"sec-ch-ua":                     `"Chromium";v="158", "Not.A/Brand";v="24", "Google Chrome";v="158"`,
		"sec-ch-ua-mobile":              "?0",
		"sec-ch-ua-full-version":        `"158.0.8127.108"`,
		"sec-ch-ua-arch":                `"x86"`,
		"sec-ch-ua-platform":            `"Windows"`,
		"sec-ch-ua-platform-version":    `"15.0.0"`,
		"sec-ch-ua-model":               `""`,
		"sec-ch-prefers-color-scheme":   "light",
		"sec-ch-prefers-reduced-motion": "reduce",
		"upgrade-insecure-requests":     "1",
		"accept":                        "text/html,application/xhtml+xml,application/xml;q=0.9,image/jxl,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7",
		"sec-fetch-site":                "none",
		"sec-fetch-mode":                "navigate",
		"sec-fetch-user":                "?1",
		"sec-fetch-dest":                "document",
		"accept-encoding":               "gzip, deflate, br, zstd",
		"accept-language":               "en-US,en;q=0.9",
		"priority":                      "u=0, i",
		"cookie":                        "sid=abc",
	}
	for k, want := range checks {
		if got := req.Header.Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}
	order := req.Header[fhttp.HeaderOrderKey]
	if len(order) == 0 || order[0] != "content-type" || order[len(order)-1] != "cookie" {
		t.Fatalf("unexpected HeaderOrderKey: %v", order)
	}
}

func TestRunnerDecompressesGzipResponse(t *testing.T) {
	const wantBody = `{"ok":true,"compressed":"gzip"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("expected Accept-Encoding to include gzip, got %q", r.Header.Get("Accept-Encoding"))
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write([]byte(wantBody))
		_ = gz.Close()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      "gzip-url-task",
		TaskType:  "url",
		URL:       srv.URL,
		Method:    "GET",
		ProfileID: profiles[0].ID,
		Enabled:   true,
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
		t.Fatalf("expected success, got %s: %s", logEntry.Status, logEntry.Message)
	}
	if logEntry.ResponseSnippet != wantBody {
		t.Fatalf("ResponseSnippet = %q, want %q", logEntry.ResponseSnippet, wantBody)
	}
}

func TestRunnerEndToEndLocalServer(t *testing.T) {
	var gotCookie, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotUA = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"msg":"signed in"}`))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{
		Name: "Built-in Store",
		Type: "cookie_store",
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         "127.0.0.1",
		Path:           "/",
		Name:           "session",
		Value:          "hello_world",
	}); err != nil {
		t.Fatal(err)
	}
	// Cookie for a different domain must NOT be sent
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         "other.example.com",
		Path:           "/",
		Name:           "secret",
		Value:          "should_not_leak",
	}); err != nil {
		t.Fatal(err)
	}
	assertion := store.Assertion{
		Name:      "Signed In",
		BodyRegex: "signed in",
	}
	if err := st.CreateAssertion(&assertion); err != nil {
		t.Fatal(err)
	}
	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	p := profiles[0]
	p.DefaultCookieSourceID = &cs.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}
	task := store.Task{
		URL:         srv.URL + "/api/checkin",
		ProfileID:   p.ID,
		AssertionID: &assertion.ID,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" || logEntry.HTTPStatus != 200 {
		t.Fatalf("unexpected logEntry: %+v", logEntry)
	}
	if gotCookie != "session=hello_world" {
		t.Fatalf("expected cookie 'session=hello_world', got %q", gotCookie)
	}
	if !strings.Contains(gotUA, "Windows NT 10.0; Win64; x64") {
		t.Fatalf("expected Win11 Chrome UA, got %q", gotUA)
	}
}

func TestRunnerEnvSubst(t *testing.T) {
	var gotPath, gotQuery, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		b := make([]byte, 256)
		n, _ := r.Body.Read(b)
		gotBody = string(b[:n])
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	env := store.Env{
		Name: "Checkin Env",
		Vars: map[string]string{
			"TOKEN":    "tok-abc-123",
			"ENDPOINT": "checkin",
		},
	}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatal(err)
	}

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	p := profiles[0]
	p.EnvID = &env.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		TaskType:  "url",
		ProfileID: p.ID,
		URL:       srv.URL + "/api/${ENDPOINT}?mode=${MODE:-daily}",
		Method:    "POST",
		Headers: map[string]string{
			"Authorization": "Bearer ${TOKEN}",
		},
		Body: `{"token":"${TOKEN}","region":"${REGION:-us}"}`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" || logEntry.HTTPStatus != 200 {
		t.Fatalf("unexpected logEntry: %+v", logEntry)
	}
	if gotPath != "/api/checkin" {
		t.Fatalf("expected path /api/checkin, got %q", gotPath)
	}
	if gotQuery != "mode=daily" {
		t.Fatalf("expected query mode=daily, got %q", gotQuery)
	}
	if gotAuth != "Bearer tok-abc-123" {
		t.Fatalf("expected Authorization header 'Bearer tok-abc-123', got %q", gotAuth)
	}
	if gotBody != `{"token":"tok-abc-123","region":"us"}` {
		t.Fatalf("expected substituted body, got %q", gotBody)
	}
}

func TestRunnerDebugLogging(t *testing.T) {
	largeText := strings.Repeat("A", maxDebugBodyBytes+256)
	binaryPayload := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01, 0x02}

	mode := "text"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-Resp", "resp-val")
		switch mode {
		case "text":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"hello":"world"}`))
		case "large":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(largeText))
		case "binary":
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(binaryPayload)
		}
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}

	task := store.Task{
		TaskType:  "url",
		ProfileID: profiles[0].ID,
		URL:       srv.URL + "/checkin",
		Method:    "GET",
		Headers: map[string]string{
			"X-Custom-Req": "req-val",
		},
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)

	// 1. Normal run should NOT produce DebugLog
	normalLog, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask normal: %v", err)
	}
	if normalLog.HasDebugLog || normalLog.DebugLog != "" {
		t.Fatalf("expected no debug log on normal run, got len=%d", len(normalLog.DebugLog))
	}

	// 2. RunTaskWithDebug(..., true) should capture request headers, response headers, and text body
	dbgLog, err := r.RunTaskWithDebug(context.Background(), task.ID, "manual", true)
	if err != nil {
		t.Fatalf("RunTaskWithDebug: %v", err)
	}
	if !dbgLog.HasDebugLog || dbgLog.DebugLog == "" {
		t.Fatal("expected non-empty debug log")
	}
	for _, want := range []string{
		"=== Request ===",
		"GET " + srv.URL + "/checkin",
		"X-Custom-Req: req-val",
		"User-Agent:",
		"=== Response ===",
		"X-Test-Resp: resp-val",
		"=== Response Body ===",
		`{"ok":true,"hello":"world"}`,
	} {
		if !strings.Contains(dbgLog.DebugLog, want) {
			t.Fatalf("debug log missing %q:\n%s", want, dbgLog.DebugLog)
		}
	}

	// 3. Per-task DebugMode=true should capture debug log on normal RunTask, and truncate >1MiB text body
	task.DebugMode = true
	if err := st.UpdateTask(&task); err != nil {
		t.Fatal(err)
	}
	mode = "large"
	largeLog, err := r.RunTask(context.Background(), task.ID, "cron")
	if err != nil {
		t.Fatalf("RunTask large: %v", err)
	}
	if !strings.Contains(largeLog.DebugLog, "...(truncated at 1 MiB)") {
		t.Fatalf("expected 1 MiB truncation marker in debug log")
	}

	// 4. Binary response body should be omitted
	mode = "binary"
	binLog, err := r.RunTask(context.Background(), task.ID, "cron")
	if err != nil {
		t.Fatalf("RunTask binary: %v", err)
	}
	if !strings.Contains(binLog.DebugLog, "[binary body omitted:") {
		t.Fatalf("expected binary body omitted message, got:\n%s", binLog.DebugLog)
	}
}

func TestRunnerTaskCookieCache(t *testing.T) {
	var gotCookie string
	respCode := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		w.WriteHeader(respCode)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Unreachable CloudCookie server: only succeeds if cache is used
	cs := store.CookieSource{
		Name:      "CloudCookie",
		Type:      "cloudcookie",
		ServerURL: "http://127.0.0.1:1",
		E2EKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Slot:      1,
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatal(err)
	}
	p := profiles[0]
	p.DefaultCookieSourceID = &cs.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	task1 := store.Task{
		TaskType:    "url",
		ProfileID:   p.ID,
		URL:         srv.URL + "/checkin",
		Method:      "GET",
		CacheCookie: true,
	}
	if err := st.CreateTask(&task1); err != nil {
		t.Fatal(err)
	}
	task2 := store.Task{
		TaskType:    "url",
		ProfileID:   p.ID,
		URL:         srv.URL + "/checkin",
		Method:      "GET",
		CacheCookie: true,
	}
	if err := st.CreateTask(&task2); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	// Seed cache for task1 with an expirationDate in the past; cached cookies must ignore expirationDate.
	if err := st.SetTaskCookieCache(task1.ID, cs.ID, `{"cookies":{"127.0.0.1":[{"name":"sid","value":"cached123","domain":"127.0.0.1","path":"/","expirationDate":1000}]}}`); err != nil {
		t.Fatal(err)
	}

	// 1. task1 uses cached cookie without hitting CloudCookie server
	log1, err := r.RunTask(context.Background(), task1.ID, "manual")
	if err != nil || log1.Status != "success" {
		t.Fatalf("expected task1 success from cache, got %+v err=%v", log1, err)
	}
	if gotCookie != "sid=cached123" {
		t.Fatalf("expected cached cookie 'sid=cached123', got %q", gotCookie)
	}

	// 2. task2 must NOT share task1's cache (fails trying to reach CloudCookie server)
	log2, err := r.RunTask(context.Background(), task2.ID, "manual")
	if err != nil || log2.Status != "failed" || !strings.Contains(log2.Message, "cookie error") {
		t.Fatalf("expected task2 to not share task1 cache and fail cookie fetch, got %+v err=%v", log2, err)
	}

	// 3. Network layer error on task1 must NOT clear task1's cache
	srvURL := srv.URL
	srv.Close()
	netLog, err := r.RunTask(context.Background(), task1.ID, "manual")
	if err != nil || netLog.Status != "failed" {
		t.Fatalf("expected network failure, got %+v err=%v", netLog, err)
	}
	csID, cachedJSON, stale, err := st.GetTaskCookieCache(task1.ID)
	if err != nil || csID != cs.ID || cachedJSON == "" || stale {
		t.Fatalf("expected fresh cache preserved on network error, got csID=%d json=%q stale=%v err=%v", csID, cachedJSON, stale, err)
	}
	_ = srvURL

	// 4. HTTP layer error (e.g. 401) must mark task1's cache stale while preserving last successful cache
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("unauthorized"))
	}))
	defer srv2.Close()
	task1.URL = srv2.URL + "/checkin"
	if err := st.UpdateTask(&task1); err != nil {
		t.Fatal(err)
	}
	httpLog, err := r.RunTask(context.Background(), task1.ID, "manual")
	if err != nil || httpLog.Status != "failed" || httpLog.HTTPStatus != 401 {
		t.Fatalf("expected 401 HTTP failure, got %+v err=%v", httpLog, err)
	}
	csID, cachedJSON, stale, err = st.GetTaskCookieCache(task1.ID)
	if err != nil || csID != cs.ID || cachedJSON == "" || !stale {
		t.Fatalf("expected cache marked stale and preserved on HTTP 401 error, got csID=%d json=%q stale=%v err=%v", csID, cachedJSON, stale, err)
	}

	// 5. Next run with stale cache must NOT use stale cache (fetches from CloudCookie server) and must preserve last successful cache if it still fails
	staleLog, err := r.RunTask(context.Background(), task1.ID, "manual")
	if err != nil || staleLog.Status != "failed" || !strings.Contains(staleLog.Message, "cookie error") {
		t.Fatalf("expected stale cache to be bypassed and trigger fresh cookie fetch, got %+v err=%v", staleLog, err)
	}
	csID, cachedJSON, stale, err = st.GetTaskCookieCache(task1.ID)
	if err != nil || csID != cs.ID || cachedJSON == "" || !stale {
		t.Fatalf("expected last successful cache preserved as stale after failed refresh, got csID=%d json=%q stale=%v err=%v", csID, cachedJSON, stale, err)
	}
}

func TestTaskEnvMergeURLOnceAndJSTemplate(t *testing.T) {
	var gotHeader string
	var gotBody string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeader = r.Header.Get("X-Target-URL")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	env := store.Env{
		Name: "profile-env",
		Vars: map[string]string{
			"TOKEN": "from-profile",
			"PATH":  "from-profile-path",
			"URL":   "https://should-be-overridden.invalid",
		},
	}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	prof := profiles[0]
	prof.EnvID = &env.ID
	if err := st.UpdateProfile(&prof); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}

	// 1. URL task: Task Env overrides Profile Env, URL is resolved once and written to env["URL"]
	urlTask := store.Task{
		Name:      "url-env-test",
		TaskType:  "url",
		ProfileID: prof.ID,
		URL:       srv.URL + "/${PATH}",
		Method:    "POST",
		Headers:   map[string]string{"X-Target-URL": "${URL}"},
		Body:      "token=${TOKEN}&url=${URL}",
		Env:       "PATH=checkin\nTOKEN=from-task",
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(&urlTask); err != nil {
		t.Fatalf("CreateTask urlTask: %v", err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || logEntry.Status != "success" {
		t.Fatalf("urlTask failed: %+v err=%v", logEntry, err)
	}
	expectedURL := srv.URL + "/checkin"
	if gotPath != "/checkin" {
		t.Fatalf("expected path /checkin, got %q", gotPath)
	}
	if gotHeader != expectedURL {
		t.Fatalf("expected X-Target-URL=%q, got %q", expectedURL, gotHeader)
	}
	if gotBody != "token=from-task&url="+expectedURL {
		t.Fatalf("unexpected body: %q", gotBody)
	}

	// 2. JS task with Template + Task Env + once-resolved URL
	tpl := store.Template{
		Name: "js-tpl",
		Type: "js",
		Script: `
(async () => {
  if (!process.env.URL) throw new Error("missing process.env.URL");
  const res = await fetch(process.env.URL, {
    method: "POST",
    headers: { "X-Target-URL": process.env.URL },
    body: "token=" + process.env.TOKEN + "&url=" + process.env.URL
  });
  if (!res.ok) throw new Error("status " + res.status);
  return 0;
})()
`,
	}
	if err := st.CreateTemplate(&tpl); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}

	jsTask := store.Task{
		Name:       "js-tpl-test",
		TaskType:   "js",
		TemplateID: &tpl.ID,
		ProfileID:  prof.ID,
		URL:        srv.URL + "/${PATH}",
		Env:        "PATH=js-checkin\nTOKEN=from-js-task",
		CronExpr:   "0 8 * * *",
		Enabled:    true,
	}
	if err := st.CreateTask(&jsTask); err != nil {
		t.Fatalf("CreateTask jsTask: %v", err)
	}

	gotPath, gotHeader, gotBody = "", "", ""
	jsLog, err := r.RunTask(context.Background(), jsTask.ID, "manual")
	if err != nil || jsLog.Status != "success" {
		t.Fatalf("jsTask failed: %+v err=%v", jsLog, err)
	}
	expectedJSURL := srv.URL + "/js-checkin"
	if gotPath != "/js-checkin" || gotHeader != expectedJSURL || gotBody != "token=from-js-task&url="+expectedJSURL {
		t.Fatalf("unexpected jsTask HTTP call: path=%q header=%q body=%q", gotPath, gotHeader, gotBody)
	}
}

func TestBuildScopedCookiePayloadAndJSMultiFetch(t *testing.T) {
	src := &cloudcookie.SlotDataPayload{
		SchemaVersion: 1,
		Slot:          2,
		InstanceName:  "main",
		UpdatedAt:     123456,
		CookieCount:   4,
		DomainCount:   3,
		Cookies: map[string][]cloudcookie.SerializedCookie{
			"a.example.com": {
				{Name: "sid", Value: "a1", Domain: "a.example.com", Path: "/"},
			},
			"b.example.com": {
				{Name: "tok", Value: "b1", Domain: "b.example.com", Path: "/api"},
			},
			"unrelated.com": {
				{Name: "other1", Value: "x", Domain: "unrelated.com", Path: "/"},
				{Name: "other2", Value: "y", Domain: "unrelated.com", Path: "/"},
			},
		},
	}

	// Simulate JS task calling fetch on a.example.com twice and b.example.com once
	m1, err := cloudcookie.MatchCookiesForURL(src, "https://a.example.com/1")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := cloudcookie.MatchCookiesForURL(src, "https://a.example.com/2")
	if err != nil {
		t.Fatal(err)
	}
	m3, err := cloudcookie.MatchCookiesForURL(src, "https://b.example.com/api/me")
	if err != nil {
		t.Fatal(err)
	}

	var combined []cloudcookie.SerializedCookie
	combined = append(combined, m1...)
	combined = append(combined, m2...)
	combined = append(combined, m3...)

	scoped := buildScopedCookiePayload(src, combined)
	if scoped.CookieCount != 2 || scoped.DomainCount != 2 {
		t.Fatalf("expected 2 cookies across 2 domains, got cookieCount=%d domainCount=%d", scoped.CookieCount, scoped.DomainCount)
	}
	if _, ok := scoped.Cookies["unrelated.com"]; ok {
		t.Fatalf("expected unrelated.com cookies to be excluded from scoped cache")
	}
	if len(scoped.Cookies["a.example.com"]) != 1 || len(scoped.Cookies["b.example.com"]) != 1 {
		t.Fatalf("expected deduplicated cookies for a.example.com and b.example.com, got %+v", scoped.Cookies)
	}
}

func TestCloudCookieAllSlotsRotation(t *testing.T) {
	e2eKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	rootKey, err := cloudcookie.ParseRootKey(e2eKey)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := cloudcookie.DeriveKeys(rootKey)
	if err != nil {
		t.Fatal(err)
	}

	bookmarksSlot := uint32(4)
	slot0Meta := cloudcookie.Slot0Payload{
		SchemaVersion: 1,
		BookmarksSlot: &bookmarksSlot,
		Slots: map[string]cloudcookie.SlotMetaEntry{
			"1": {Slot: 1, Name: "Account 1", Type: "cookies", UpdatedAt: 300},
			"2": {Slot: 2, Name: "Account 2", Type: "cookies", UpdatedAt: 200},
			"3": {Slot: 3, Name: "Account 3", Type: "cookies", UpdatedAt: 100},
			"4": {Slot: 4, Name: "Bookmarks", Type: "bookmarks", UpdatedAt: 400},
		},
	}

	slotCookies := map[uint32]string{
		1: "slot1",
		2: "slot2",
		3: "slot3",
	}

	ccServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cloudcookie.SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Action {
		case "list":
			_ = json.NewEncoder(w).Encode(cloudcookie.SyncResponse{
				OK:       true,
				Action:   "list",
				ClientID: keys.ClientID,
				Slots: []cloudcookie.ListSlotEntry{
					{Slot: 0, Version: 1},
					{Slot: 1, Version: 1},
					{Slot: 2, Version: 1},
					{Slot: 3, Version: 1},
					{Slot: 4, Version: 1},
				},
			})
		case "get":
			if req.Slot == nil {
				http.Error(w, "missing slot", http.StatusBadRequest)
				return
			}
			slot := *req.Slot
			var plain []byte
			if slot == 0 {
				plain, _ = json.Marshal(slot0Meta)
			} else if val, ok := slotCookies[slot]; ok {
				payload := cloudcookie.SlotDataPayload{
					SchemaVersion: 1,
					Slot:          slot,
					Cookies: map[string][]cloudcookie.SerializedCookie{
						"127.0.0.1": {
							{Name: "sid", Value: val, Domain: "127.0.0.1", Path: "/"},
						},
					},
				}
				plain, _ = json.Marshal(payload)
			} else {
				http.Error(w, "unknown slot", http.StatusNotFound)
				return
			}
			enc, err := cloudcookie.EncryptSlot(keys.EncKey, keys.ClientID, slot, 1, plain)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(cloudcookie.SyncResponse{
				OK:        true,
				Action:    "get",
				ClientID:  keys.ClientID,
				Slot:      &slot,
				Version:   1,
				Encrypted: enc,
			})
		default:
			http.Error(w, "unsupported action", http.StatusBadRequest)
		}
	}))
	defer ccServer.Close()

	// Target server: controls which cookie values succeed
	succeedFor := map[string]bool{"sid=slot2": true}
	var seenCookies []string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := r.Header.Get("Cookie")
		seenCookies = append(seenCookies, c)
		if succeedFor[c] {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("unauthorized"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{
		Name:      "CloudCookie All",
		Type:      "cloudcookie",
		ServerURL: ccServer.URL,
		E2EKey:    e2eKey,
		Slot:      -1,
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatal(err)
	}
	p := profiles[0]
	p.DefaultCookieSourceID = &cs.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	urlTask := store.Task{
		Name:        "URL All Slots",
		TaskType:    "url",
		ProfileID:   p.ID,
		URL:         targetSrv.URL + "/checkin",
		Method:      "GET",
		CacheCookie: true,
	}
	if err := st.CreateTask(&urlTask); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)

	// Run 1: starts at slot 1 -> fails (401)
	log1, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log1.Status != "failed" {
		t.Fatalf("run 1: expected failed, got %+v err=%v", log1, err)
	}
	// Run 2: rotates to slot 2 -> succeeds (200)
	log2, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log2.Status != "success" {
		t.Fatalf("run 2: expected success, got %+v err=%v", log2, err)
	}
	// Run 3: stays on slot 2 -> succeeds (200)
	log3, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log3.Status != "success" {
		t.Fatalf("run 3: expected success, got %+v err=%v", log3, err)
	}
	// Run 4: slot 2 now fails -> stays failed, marks rotate
	succeedFor["sid=slot2"] = false
	succeedFor["sid=slot3"] = true
	log4, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log4.Status != "failed" {
		t.Fatalf("run 4: expected failed, got %+v err=%v", log4, err)
	}
	// Run 5: rotates to slot 3 -> succeeds
	log5, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log5.Status != "success" {
		t.Fatalf("run 5: expected success, got %+v err=%v", log5, err)
	}
	// Run 6: slot 3 now fails -> marks rotate
	succeedFor["sid=slot3"] = false
	succeedFor["sid=slot1"] = true
	log6, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log6.Status != "failed" {
		t.Fatalf("run 6: expected failed, got %+v err=%v", log6, err)
	}
	// Run 7: wraps around to slot 1 -> succeeds
	log7, err := r.RunTask(context.Background(), urlTask.ID, "manual")
	if err != nil || log7.Status != "success" {
		t.Fatalf("run 7: expected success, got %+v err=%v", log7, err)
	}

	wantCookies := []string{
		"sid=slot1",
		"sid=slot2",
		"sid=slot2",
		"sid=slot2",
		"sid=slot3",
		"sid=slot3",
		"sid=slot1",
	}
	if len(seenCookies) != len(wantCookies) {
		t.Fatalf("expected %d requests, got %d (%v)", len(wantCookies), len(seenCookies), seenCookies)
	}
	for i, want := range wantCookies {
		if seenCookies[i] != want {
			t.Fatalf("request %d: expected cookie %q, got %q (all=%v)", i+1, want, seenCookies[i], seenCookies)
		}
	}

	// Also verify JS task rotation
	jsTask := store.Task{
		Name:      "JS All Slots",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `async function main() {
			const res = await fetch("` + targetSrv.URL + `/js");
			if (res.status !== 200) {
				throw new Error("unauthorized: " + res.status);
			}
		}
		main();`,
	}
	if err := st.CreateTask(&jsTask); err != nil {
		t.Fatal(err)
	}
	succeedFor["sid=slot1"] = false
	succeedFor["sid=slot2"] = true
	seenCookies = nil

	jsLog1, err := r.RunTask(context.Background(), jsTask.ID, "manual")
	if err != nil || jsLog1.Status != "failed" {
		t.Fatalf("js run 1: expected failed, got %+v err=%v", jsLog1, err)
	}
	jsLog2, err := r.RunTask(context.Background(), jsTask.ID, "manual")
	if err != nil || jsLog2.Status != "success" {
		t.Fatalf("js run 2: expected success, got %+v err=%v", jsLog2, err)
	}
	if len(seenCookies) != 2 || seenCookies[0] != "sid=slot1" || seenCookies[1] != "sid=slot2" {
		t.Fatalf("js task cookies: expected [sid=slot1 sid=slot2], got %v", seenCookies)
	}
}

func TestCancelTaskStopsAllConcurrentInstances(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	defer close(release)

	task := store.Task{
		Name:           "cancel-concurrent",
		TaskType:       "url",
		ProfileID:      profiles[0].ID,
		URL:            srv.URL,
		TimeoutSeconds: 30,
		Enabled:        true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	done1 := make(chan store.TaskLog, 1)
	done2 := make(chan store.TaskLog, 1)

	go func() {
		l, _ := r.RunTask(context.Background(), task.ID, "manual")
		done1 <- l
	}()
	go func() {
		l, _ := r.RunTask(context.Background(), task.ID, "cron")
		done2 <- l
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for concurrent runs to start")
		}
	}

	r.CancelTask(task.ID)

	for i, ch := range []chan store.TaskLog{done1, done2} {
		select {
		case l := <-ch:
			if l.Status != "failed" {
				t.Fatalf("run %d expected failed status after cancel, got %+v", i+1, l)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("run %d did not stop after CancelTask", i+1)
		}
	}
}

func TestCloudCookieSmartSlotSelection(t *testing.T) {
	e2eKey := "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	rootKey, err := cloudcookie.ParseRootKey(e2eKey)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := cloudcookie.DeriveKeys(rootKey)
	if err != nil {
		t.Fatal(err)
	}

	now := float64(time.Now().Unix())
	expShort := now + 1000
	expMid := now + 5000
	expLong := now + 10000
	expHugeCF := now + 90000

	slot0Meta := cloudcookie.Slot0Payload{
		SchemaVersion: 1,
		Slots: map[string]cloudcookie.SlotMetaEntry{
			"1": {Slot: 1, Name: "Slot 1", Type: "cookies", UpdatedAt: 300},
			"2": {Slot: 2, Name: "Slot 2", Type: "cookies", UpdatedAt: 200},
			"3": {Slot: 3, Name: "Slot 3", Type: "cookies", UpdatedAt: 100},
		},
	}

	// Dynamic per-slot payloads so we can update slot 3 later to test slot = 0 re-evaluation.
	slotPayloads := map[uint32]cloudcookie.SlotDataPayload{
		// Slot 1 has a huge cf_clearance, but older auth cookie.
		1: {
			SchemaVersion: 1,
			Slot:          1,
			UpdatedAt:     300,
			Cookies: map[string][]cloudcookie.SerializedCookie{
				"127.0.0.1": {
					{Name: "cf_clearance", Value: "cf1", Domain: "127.0.0.1", Path: "/", ExpirationDate: &expHugeCF},
					{Name: "sid", Value: "slot1", Domain: "127.0.0.1", Path: "/", ExpirationDate: &expShort},
				},
			},
		},
		// Slot 2 has the newest non-CDN cookie initially.
		2: {
			SchemaVersion: 1,
			Slot:          2,
			UpdatedAt:     200,
			Cookies: map[string][]cloudcookie.SerializedCookie{
				"127.0.0.1": {
					{Name: "sid", Value: "slot2", Domain: "127.0.0.1", Path: "/", ExpirationDate: &expMid},
				},
			},
		},
		// Slot 3 initially has cookies only for another domain.
		3: {
			SchemaVersion: 1,
			Slot:          3,
			UpdatedAt:     100,
			Cookies: map[string][]cloudcookie.SerializedCookie{
				"other.example.com": {
					{Name: "sid", Value: "other", Domain: "other.example.com", Path: "/", ExpirationDate: &expLong},
				},
			},
		},
	}

	ccServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cloudcookie.SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Action == "list" {
			_ = json.NewEncoder(w).Encode(cloudcookie.SyncResponse{
				OK:     true,
				Action: "list",
				Slots: []cloudcookie.ListSlotEntry{
					{Slot: 0, Version: 1},
					{Slot: 1, Version: 1},
					{Slot: 2, Version: 1},
					{Slot: 3, Version: 1},
				},
			})
			return
		}
		slot := *req.Slot
		var plain []byte
		if slot == 0 {
			plain, _ = json.Marshal(slot0Meta)
		} else if p, ok := slotPayloads[slot]; ok {
			plain, _ = json.Marshal(p)
		} else {
			http.Error(w, "unknown slot", http.StatusNotFound)
			return
		}
		enc, err := cloudcookie.EncryptSlot(keys.EncKey, keys.ClientID, slot, 1, plain)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(cloudcookie.SyncResponse{
			OK:        true,
			Action:    "get",
			ClientID:  keys.ClientID,
			Slot:      &slot,
			Version:   1,
			Encrypted: enc,
		})
	}))
	defer ccServer.Close()

	var seenCookies []string
	failNext := false
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := r.Header.Get("Cookie")
		seenCookies = append(seenCookies, c)
		if failNext {
			failNext = false
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatal(err)
	}
	p := profiles[0]

	// 1) Test slot = -1: picks slot 2 on initial run (newest non-CDN cookie for URL),
	//    and remembers slot 2 even after slot 3 gets a newer cookie.
	csAll := store.CookieSource{
		Name:      "Smart All",
		Type:      "cloudcookie",
		ServerURL: ccServer.URL,
		E2EKey:    e2eKey,
		Slot:      -1,
	}
	if err := st.CreateCookieSource(&csAll); err != nil {
		t.Fatal(err)
	}
	p.DefaultCookieSourceID = &csAll.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	jsAllTask := store.Task{
		Name:      "JS Smart Initial",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `async function main() {
			const res = await fetch("` + targetSrv.URL + `/api");
			if (res.status !== 200) throw new Error("status " + res.status);
		}
		main();`,
	}
	if err := st.CreateTask(&jsAllTask); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	log1, err := r.RunTask(context.Background(), jsAllTask.ID, "manual")
	if err != nil || log1.Status != "success" {
		t.Fatalf("slot=-1 run 1 expected success, got %+v err=%v", log1, err)
	}
	if len(seenCookies) != 1 || !strings.Contains(seenCookies[0], "sid=slot2") {
		t.Fatalf("slot=-1 run 1 expected sid=slot2, got %v", seenCookies)
	}

	// 2) Test slot = 0: always selects newest matching cookies for URL on every run,
	//    does NOT remember previous slot or rotate on failure.
	csZero := store.CookieSource{
		Name:      "Smart Zero",
		Type:      "cloudcookie",
		ServerURL: ccServer.URL,
		E2EKey:    e2eKey,
		Slot:      0,
	}
	if err := st.CreateCookieSource(&csZero); err != nil {
		t.Fatal(err)
	}
	p.DefaultCookieSourceID = &csZero.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}
	urlZeroTask := store.Task{
		Name:        "URL Slot 0",
		TaskType:    "url",
		ProfileID:   p.ID,
		URL:         targetSrv.URL + "/check",
		Method:      "GET",
		CacheCookie: true,
	}
	if err := st.CreateTask(&urlZeroTask); err != nil {
		t.Fatal(err)
	}

	seenCookies = nil
	// Run 1: slot 2 is newest -> fails intentionally
	failNext = true
	zLog1, err := r.RunTask(context.Background(), urlZeroTask.ID, "manual")
	if err != nil || zLog1.Status != "failed" {
		t.Fatalf("slot=0 run 1 expected failed, got %+v err=%v", zLog1, err)
	}
	// Run 2: slot=0 does NOT rotate away from slot 2 on failure; still picks slot 2
	zLog2, err := r.RunTask(context.Background(), urlZeroTask.ID, "manual")
	if err != nil || zLog2.Status != "success" {
		t.Fatalf("slot=0 run 2 expected success, got %+v err=%v", zLog2, err)
	}
	// Update slot 3 to have the newest cookie for 127.0.0.1
	slotPayloads[3] = cloudcookie.SlotDataPayload{
		SchemaVersion: 1,
		Slot:          3,
		UpdatedAt:     500,
		Cookies: map[string][]cloudcookie.SerializedCookie{
			"127.0.0.1": {
				{Name: "sid", Value: "slot3", Domain: "127.0.0.1", Path: "/", ExpirationDate: &expLong},
			},
		},
	}
	// Simulate TTL expiry so Runner re-fetches from the server
	r.resetCloudCookieClientCache()
	// Run 3: slot=0 immediately switches to slot 3 without any failure/rotation
	zLog3, err := r.RunTask(context.Background(), urlZeroTask.ID, "manual")
	if err != nil || zLog3.Status != "success" {
		t.Fatalf("slot=0 run 3 expected success, got %+v err=%v", zLog3, err)
	}
	wantZero := []string{"sid=slot2", "sid=slot2", "sid=slot3"}
	if len(seenCookies) != len(wantZero) {
		t.Fatalf("slot=0 expected %d requests, got %d (%v)", len(wantZero), len(seenCookies), seenCookies)
	}
	for i, w := range wantZero {
		if seenCookies[i] != w {
			t.Fatalf("slot=0 request %d: expected %q, got %q", i+1, w, seenCookies[i])
		}
	}
}

func TestCDPProxyDelayedCookieInjection(t *testing.T) {
	sess := &cdpProxySession{}
	if got := sess.pickInitialNavigationURL("about:blank"); got != "" {
		t.Fatalf("expected empty for about:blank, got %q", got)
	}
	sess.maybeInjectCookiesForClientCommand([]byte(`{"id":1,"method":"Target.createTarget","params":{"url":"about:blank"}}`))
	if got := sess.pickInitialNavigationURL(""); got != "" {
		t.Fatalf("expected empty after about:blank createTarget, got %q", got)
	}

	// Simulate non-nil cm so maybeInjectCookiesForClientCommand records firstTargetURL.
	sess.proxy = &virtualCDPProxy{cm: &cookieMatcher{}}
	sess.maybeInjectCookiesForClientCommand([]byte(`{"id":2,"method":"Target.createTarget","params":{"url":"https://example.com/login"}}`))
	if got := sess.pickInitialNavigationURL(""); got != "https://example.com/login" {
		t.Fatalf("expected https://example.com/login, got %q", got)
	}
}

func TestRunnerGlobalQueueConcurrencyAndDedup(t *testing.T) {
	var current atomic.Int32
	var maxSeen atomic.Int32
	gate := make(chan struct{})
	started1 := make(chan struct{}, 4)
	bypassStarted := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bypass" {
			select {
			case bypassStarted <- struct{}{}:
			default:
			}
			<-gate
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		c := current.Add(1)
		for {
			prev := maxSeen.Load()
			if c <= prev || maxSeen.CompareAndSwap(prev, c) {
				break
			}
		}
		select {
		case started1 <- struct{}{}:
		default:
		}
		<-gate
		current.Add(-1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	profiles, _ := st.ListProfiles()

	var taskIDs []int64
	for i := 0; i < 4; i++ {
		tk := store.Task{
			Name:      fmt.Sprintf("q-task-%d", i),
			URL:       srv.URL,
			ProfileID: profiles[0].ID,
			CronExpr:  "0 8 * * *",
			Enabled:   true,
		}
		if err := st.CreateTask(&tk); err != nil {
			t.Fatal(err)
		}
		taskIDs = append(taskIDs, tk.ID)
	}

	r := NewRunner(st, nil)
	r.SetMaxConcurrency(1)

	// Start task 0 -> takes the single running slot
	done0 := make(chan error, 1)
	go func() {
		_, err := r.RunTask(context.Background(), taskIDs[0], "cron")
		done0 <- err
	}()
	<-started1

	// Enqueue task 1 -> should wait in queue
	done1 := make(chan error, 1)
	go func() {
		_, err := r.RunTask(context.Background(), taskIDs[1], "manual")
		done1 <- err
	}()

	// Wait until task 1 is queued
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !r.IsQueued(taskIDs[1]) {
		time.Sleep(5 * time.Millisecond)
	}
	if !r.IsQueued(taskIDs[1]) {
		t.Fatalf("expected task %d to be queued", taskIDs[1])
	}

	// Attempting to queue task 1 again should be rejected with ErrTaskAlreadyQueued
	if _, err := r.RunTask(context.Background(), taskIDs[1], "cron"); !errors.Is(err, ErrTaskAlreadyQueued) {
		t.Fatalf("expected ErrTaskAlreadyQueued, got %v", err)
	}

	// BypassQueue (manual single / MCP) should execute immediately without waiting in the global queue
	bypassTask := store.Task{
		Name:      "bypass-task",
		URL:       srv.URL + "/bypass",
		ProfileID: profiles[0].ID,
		CronExpr:  "0 8 * * *",
		Enabled:   true,
	}
	if err := st.CreateTask(&bypassTask); err != nil {
		t.Fatal(err)
	}
	immediateDone := make(chan error, 1)
	go func() {
		_, err := r.RunTaskWithConfig(context.Background(), bypassTask.ID, "manual", RunOptions{BypassQueue: true})
		immediateDone <- err
	}()
	select {
	case <-bypassStarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected BypassQueue task to start immediately even when queue is full")
	}

	// EnqueueBatch should skip task 1 (already queued) and dedup task 2
	queued, status := r.EnqueueBatch([]int64{taskIDs[1], taskIDs[2], taskIDs[2], taskIDs[3]}, false)
	if queued != 2 || status.Running != 1 || status.Pending != 3 {
		t.Fatalf("unexpected EnqueueBatch result: queued=%d status=%+v", queued, status)
	}

	// Increasing concurrency to 2 should immediately dispatch task 1
	r.SetMaxConcurrency(2)
	<-started1

	close(gate)
	if err := <-done0; err != nil {
		t.Fatalf("task 0 err: %v", err)
	}
	if err := <-done1; err != nil {
		t.Fatalf("task 1 err: %v", err)
	}
	if err := <-immediateDone; err != nil {
		t.Fatalf("immediate bypass task err: %v", err)
	}

	// Wait for batch tasks to finish
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := r.QueueStatus()
		if st.Pending == 0 && st.Running == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := r.QueueStatus(); st.Pending != 0 || st.Running != 0 {
		t.Fatalf("expected empty queue, got %+v", st)
	}
	if maxSeen.Load() > 2 {
		t.Fatalf("expected max concurrency <= 2, got %d", maxSeen.Load())
	}
}

func TestRunnerSharedCloudCookieClientCache(t *testing.T) {
	e2eKey1 := strings.Repeat("11", 32)
	e2eKey2 := strings.Repeat("22", 32)
	root1, _ := cloudcookie.ParseRootKey(e2eKey1)
	keys1, _ := cloudcookie.DeriveKeys(root1)
	root2, _ := cloudcookie.ParseRootKey(e2eKey2)
	keys2, _ := cloudcookie.DeriveKeys(root2)

	var ccHits atomic.Int32
	expLong := float64(time.Now().Add(24 * time.Hour).Unix())
	ccSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ccHits.Add(1)
		var req cloudcookie.SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		k := keys1
		val := "c1"
		if req.ClientID == keys2.ClientID {
			k = keys2
			val = "c2"
		}
		slot := uint32(1)
		if req.Slot != nil {
			slot = *req.Slot
		}
		plain, _ := json.Marshal(cloudcookie.SlotDataPayload{
			SchemaVersion: 1,
			Slot:          slot,
			Cookies: map[string][]cloudcookie.SerializedCookie{
				"127.0.0.1": {{Name: "sid", Value: val, Domain: "127.0.0.1", Path: "/", ExpirationDate: &expLong}},
			},
		})
		enc, _ := cloudcookie.EncryptSlot(k.EncKey, k.ClientID, slot, 1, plain)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cloudcookie.SyncResponse{
			OK:        true,
			Action:    "get",
			ClientID:  k.ClientID,
			Slot:      &slot,
			Version:   1,
			Encrypted: enc,
		})
	}))
	defer ccSrv.Close()

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs1 := store.CookieSource{Name: "CC1", Type: "cloudcookie", ServerURL: ccSrv.URL, E2EKey: e2eKey1, Slot: 1}
	cs1Dup := store.CookieSource{Name: "CC1-Dup", Type: "cloudcookie", ServerURL: ccSrv.URL + "/", E2EKey: e2eKey1, Slot: 1}
	cs2 := store.CookieSource{Name: "CC2", Type: "cloudcookie", ServerURL: ccSrv.URL, E2EKey: e2eKey2, Slot: 1}
	for _, cs := range []*store.CookieSource{&cs1, &cs1Dup, &cs2} {
		if err := st.CreateCookieSource(cs); err != nil {
			t.Fatal(err)
		}
	}

	p1 := store.Profile{Name: "P1", DefaultCookieSourceID: &cs1.ID}
	p1Dup := store.Profile{Name: "P1-Dup", DefaultCookieSourceID: &cs1Dup.ID}
	p2 := store.Profile{Name: "P2", DefaultCookieSourceID: &cs2.ID}
	for _, p := range []*store.Profile{&p1, &p1Dup, &p2} {
		if err := st.CreateProfile(p); err != nil {
			t.Fatal(err)
		}
	}

	// CacheCookie: false ensures only Runner's shared CloudCookie client cache is exercised.
	task1 := store.Task{Name: "T1", TaskType: "url", ProfileID: p1.ID, URL: targetSrv.URL, Method: "GET", CacheCookie: false}
	task2 := store.Task{Name: "T2", TaskType: "url", ProfileID: p1Dup.ID, URL: targetSrv.URL, Method: "GET", CacheCookie: false}
	task3 := store.Task{Name: "T3", TaskType: "url", ProfileID: p2.ID, URL: targetSrv.URL, Method: "GET", CacheCookie: false}
	for _, tk := range []*store.Task{&task1, &task2, &task3} {
		if err := st.CreateTask(tk); err != nil {
			t.Fatal(err)
		}
	}

	r := NewRunner(st, nil)
	c1, err := r.getOrCreateCloudCookieClient(cs1)
	if err != nil {
		t.Fatal(err)
	}
	c1Dup, err := r.getOrCreateCloudCookieClient(cs1Dup)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := r.getOrCreateCloudCookieClient(cs2)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c1Dup {
		t.Fatalf("expected same client instance for same server_url + client_id")
	}
	if c1 == c2 {
		t.Fatalf("expected different client instance for different client_id")
	}

	if log1, err := r.RunTask(context.Background(), task1.ID, "manual"); err != nil || log1.Status != "success" {
		t.Fatalf("task1 failed: %+v err=%v", log1, err)
	}
	if ccHits.Load() != 1 {
		t.Fatalf("expected 1 CloudCookie request after task1, got %d", ccHits.Load())
	}

	// task2 shares the same (server_url, client_id) client and must hit the short TTL cache without network requests.
	if log2, err := r.RunTask(context.Background(), task2.ID, "manual"); err != nil || log2.Status != "success" {
		t.Fatalf("task2 failed: %+v err=%v", log2, err)
	}
	if ccHits.Load() != 1 {
		t.Fatalf("expected 0 additional CloudCookie requests for task2 within TTL, got total %d", ccHits.Load())
	}

	// task3 has a different client_id and must fetch independently.
	if log3, err := r.RunTask(context.Background(), task3.ID, "manual"); err != nil || log3.Status != "success" {
		t.Fatalf("task3 failed: %+v err=%v", log3, err)
	}
	if ccHits.Load() != 2 {
		t.Fatalf("expected 2 total CloudCookie requests after task3, got %d", ccHits.Load())
	}
}

func TestRunnerPerTypeConcurrencyLimitsAndNoHeadOfLineBlocking(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	p := store.Profile{Name: "p1", TLSProfile: "chrome_158"}
	if err := st.CreateProfile(&p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	urlTpl := store.Template{Name: "url-tpl", Type: "url", Script: "return { success: true };"}
	if err := st.CreateTemplate(&urlTpl); err != nil {
		t.Fatalf("CreateTemplate url: %v", err)
	}
	bunTpl := store.Template{Name: "bun-tpl", Type: "js", FullRuntime: true, Script: "return { success: true };"}
	if err := st.CreateTemplate(&bunTpl); err != nil {
		t.Fatalf("CreateTemplate bun: %v", err)
	}

	browserTask1 := store.Task{Name: "b1", TaskType: "url", URL: "https://example.com/1", ProfileID: p.ID, RealBrowser: true}
	browserTask2 := store.Task{Name: "b2", TaskType: "url", URL: "https://example.com/2", ProfileID: p.ID, TemplateID: &urlTpl.ID}
	stdTask := store.Task{Name: "std", TaskType: "url", URL: "https://example.com/std", ProfileID: p.ID}
	bunTask1 := store.Task{Name: "bun1", TaskType: "js", Script: "return { success: true };", ProfileID: p.ID, FullRuntime: true}
	bunTask2 := store.Task{Name: "bun2", TaskType: "js", ProfileID: p.ID, TemplateID: &bunTpl.ID}
	for _, tk := range []*store.Task{&browserTask1, &browserTask2, &stdTask, &bunTask1, &bunTask2} {
		if err := st.CreateTask(tk); err != nil {
			t.Fatalf("CreateTask %s: %v", tk.Name, err)
		}
	}

	r := NewRunner(st, nil)
	r.SetConcurrencyLimits(5, 1, 1)

	// 1. First browser task acquires the single browser slot.
	relB1, err := r.acquireSlot(context.Background(), browserTask1.ID)
	if err != nil {
		t.Fatalf("acquireSlot browserTask1: %v", err)
	}

	// 2. Second browser task (via url template) must wait in queue.
	b2Acquired := make(chan func(), 1)
	go func() {
		rel, err := r.acquireSlot(context.Background(), browserTask2.ID)
		if err == nil {
			b2Acquired <- rel
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r.IsQueued(browserTask2.ID) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !r.IsQueued(browserTask2.ID) {
		t.Fatalf("expected browserTask2 to be queued while browser slot is full")
	}

	// 3. Standard URL task must NOT be head-of-line blocked by queued browserTask2.
	relStd, err := r.acquireSlot(context.Background(), stdTask.ID)
	if err != nil {
		t.Fatalf("expected stdTask to acquire slot without head-of-line blocking: %v", err)
	}
	relStd()

	// 4. Bun tasks are limited by maxBunConcurrency=1, independent of browser tasks.
	relBun1, err := r.acquireSlot(context.Background(), bunTask1.ID)
	if err != nil {
		t.Fatalf("acquireSlot bunTask1: %v", err)
	}
	bun2Acquired := make(chan func(), 1)
	go func() {
		rel, err := r.acquireSlot(context.Background(), bunTask2.ID)
		if err == nil {
			bun2Acquired <- rel
		}
	}()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r.IsQueued(bunTask2.ID) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !r.IsQueued(bunTask2.ID) {
		t.Fatalf("expected bunTask2 (via full_runtime template) to be queued while bun slot is full")
	}

	// 5. Increasing bun concurrency to 2 dispatches bunTask2 immediately.
	r.SetMaxBunConcurrency(2)
	select {
	case relBun2 := <-bun2Acquired:
		relBun2()
	case <-time.After(2 * time.Second):
		t.Fatalf("expected bunTask2 to be dispatched after SetMaxBunConcurrency(2)")
	}
	relBun1()

	// 6. Releasing browserTask1 dispatches browserTask2.
	relB1()
	select {
	case relB2 := <-b2Acquired:
		relB2()
	case <-time.After(2 * time.Second):
		t.Fatalf("expected browserTask2 to be dispatched after browserTask1 released")
	}

	if st := r.QueueStatus(); st.Pending != 0 || st.Running != 0 {
		t.Fatalf("expected empty queue at end of test, got %+v", st)
	}
}

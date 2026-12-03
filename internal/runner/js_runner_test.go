package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sagan/qdgo/internal/store"
)

func TestJSTaskReturnValues(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	p := profiles[0]
	r := NewRunner(st, nil)

	cases := []struct {
		name       string
		script     string
		wantStatus string
	}{
		{
			name:       "zero is success",
			script:     `0`,
			wantStatus: "success",
		},
		{
			name:       "non-zero int is failed",
			script:     `1`,
			wantStatus: "failed",
		},
		{
			name:       "negative number is failed",
			script:     `-2`,
			wantStatus: "failed",
		},
		{
			name:       "non-zero float is failed",
			script:     `0.5`,
			wantStatus: "failed",
		},
		{
			name:       "other value (string) is success",
			script:     `"done"`,
			wantStatus: "success",
		},
		{
			name:       "undefined is success",
			script:     `console.log("hello");`,
			wantStatus: "success",
		},
		{
			name:       "syntax or runtime error is failed",
			script:     `throw new Error("boom");`,
			wantStatus: "failed",
		},
		{
			name:       "promise resolve 0 is success",
			script:     `(async () => { return 0; })()`,
			wantStatus: "success",
		},
		{
			name:       "promise resolve non-zero is failed",
			script:     `(async () => { return 42; })()`,
			wantStatus: "failed",
		},
		{
			name:       "promise resolve object is success",
			script:     `Promise.resolve({ ok: true })`,
			wantStatus: "success",
		},
		{
			name:       "promise reject is failed",
			script:     `Promise.reject(new Error("rejected!"))`,
			wantStatus: "failed",
		},
		{
			name:       "async throw is failed",
			script:     `(async () => { throw new Error("async fail"); })()`,
			wantStatus: "failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := store.Task{
				Name:      tc.name,
				TaskType:  "js",
				ProfileID: p.ID,
				Script:    tc.script,
			}
			if err := st.CreateTask(&task); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			logEntry, err := r.RunTask(context.Background(), task.ID, "test")
			if err != nil {
				t.Fatalf("RunTask: %v", err)
			}
			if logEntry.Status != tc.wantStatus {
				t.Fatalf("got status %q (msg=%q), want %q", logEntry.Status, logEntry.Message, tc.wantStatus)
			}
		})
	}
}

func TestJSTaskFetchCookiesEnvAndFingerprint(t *testing.T) {
	var (
		gotMethod string
		gotCookie string
		gotUA     string
		gotCustom string
		gotAuth   string
		gotBody   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotCookie = r.Header.Get("Cookie")
		gotUA = r.Header.Get("User-Agent")
		gotCustom = r.Header.Get("X-Profile-Header")
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("X-Reply-Tag", "pong")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"points":100}`))
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{
		Name: "JS Cookie Store",
		Type: "cookie_store",
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         "127.0.0.1",
		Path:           "/",
		Name:           "sid",
		Value:          "cookie_from_profile",
	}); err != nil {
		t.Fatal(err)
	}

	env := store.Env{
		Name: "JS Env",
		Vars: map[string]string{
			"API_BASE":  srv.URL,
			"API_TOKEN": "secret-tok",
		},
	}
	if err := st.CreateEnv(&env); err != nil {
		t.Fatal(err)
	}

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatal(err)
	}
	p := profiles[0]
	p.DefaultCookieSourceID = &cs.ID
	p.EnvID = &env.ID
	p.CustomHeaders = map[string]string{"X-Profile-Header": "from-profile"}
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	// 1. Test auto-injected cookie, env globals, profile headers, fetch POST + json()
	task := store.Task{
		Name:      "JS Fetch Auto Cookie",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `
			(async () => {
				const res = await fetch(process.env.API_BASE + "/checkin", {
					method: "POST",
					headers: {
						"Content-Type": "application/json",
						"Authorization": "Bearer " + process.env.API_TOKEN
					},
					body: JSON.stringify({ action: "sign" })
				});
				console.log("status:", res.status, "tag:", res.headers.get("x-reply-tag"));
				if (!res.ok) return 1;
				const data = await res.json();
				return data.ok && data.points === 100 ? 0 : 2;
			})()
		`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected success, got %+v", logEntry)
	}
	if logEntry.HTTPStatus != 200 || logEntry.CookiesUsed != 1 {
		t.Fatalf("unexpected logEntry metrics: %+v", logEntry)
	}
	if !strings.Contains(logEntry.ResponseSnippet, "status: 200 tag: pong") {
		t.Fatalf("expected console output in snippet, got %q", logEntry.ResponseSnippet)
	}
	if gotMethod != "POST" || gotCookie != "sid=cookie_from_profile" || gotAuth != "Bearer secret-tok" || gotCustom != "from-profile" {
		t.Fatalf("unexpected request headers/method: method=%q cookie=%q auth=%q custom=%q", gotMethod, gotCookie, gotAuth, gotCustom)
	}
	if !strings.Contains(gotUA, "Chrome/") {
		t.Fatalf("expected Chrome UA from profile, got %q", gotUA)
	}
	if gotBody != `{"action":"sign"}` {
		t.Fatalf("unexpected body: %q", gotBody)
	}

	// 2. Test explicit Cookie header overrides profile cookie source
	task2 := store.Task{
		Name:      "JS Fetch Explicit Cookie",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `
			(async () => {
				const res = await fetch(process.env.API_BASE + "/checkin", {
					headers: { "Cookie": "sid=manual_override" }
				});
				return res.ok ? 0 : 1;
			})()
		`,
	}
	if err := st.CreateTask(&task2); err != nil {
		t.Fatal(err)
	}
	logEntry2, err := r.RunTask(context.Background(), task2.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 2: %v", err)
	}
	if logEntry2.Status != "success" || logEntry2.CookiesUsed != 0 {
		t.Fatalf("expected success with 0 auto cookies, got %+v", logEntry2)
	}
	if gotCookie != "sid=manual_override" {
		t.Fatalf("expected manual cookie override, got %q", gotCookie)
	}
}

func TestJSTaskSetTimeoutAndWebGlobals(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, _ := st.ListProfiles()
	task := store.Task{
		Name:      "JS Globals & Timer",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script: `
			(async () => {
				const u = new URL("https://example.com/path?a=1&b=hello");
				if (u.hostname !== "example.com" || u.searchParams.get("b") !== "hello") return 1;
				if (atob(btoa("qdgo")) !== "qdgo") return 2;
				await new Promise(resolve => setTimeout(resolve, 20));
				return 0;
			})()
		`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected success, got %+v", logEntry)
	}
}

func TestJSTaskCookieJarLifecycle(t *testing.T) {
	var mu sync.Mutex
	var seenCookies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenCookies = append(seenCookies, r.URL.Path+":"+r.Header.Get("Cookie"))
		mu.Unlock()

		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "temp_abc", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "updated_sid", Path: "/"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("logged-in"))
		case "/redir":
			http.SetCookie(w, &http.Cookie{Name: "redir_tok", Value: "xyz", Path: "/"})
			w.Header().Set("Location", "/after")
			w.WriteHeader(http.StatusFound)
		case "/profile", "/after", "/check-initial":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(r.Header.Get("Cookie")))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cs := store.CookieSource{
		Name: "JS Jar Cookie Store",
		Type: "cookie_store",
	}
	if err := st.CreateCookieSource(&cs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCookieStoreEntry(&store.CookieStoreEntry{
		CookieSourceID: cs.ID,
		Domain:         "127.0.0.1",
		Path:           "/",
		Name:           "sid",
		Value:          "cookie_from_profile",
	}); err != nil {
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
		Name:      "JS CookieJar Multi-Fetch",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `
			(async () => {
				const r1 = await fetch("` + srv.URL + `/login");
				if (!r1.ok) return 1;

				const r2 = await fetch("` + srv.URL + `/profile");
				const body2 = await r2.text();
				if (!body2.includes("session=temp_abc") || !body2.includes("sid=updated_sid")) return 2;
				if (body2.includes("cookie_from_profile")) return 3;

				const r3 = await fetch("` + srv.URL + `/redir", { redirect: "manual" });
				if (r3.status !== 302) return 4;

				const r4 = await fetch("` + srv.URL + `/after");
				const body4 = await r4.text();
				if (!body4.includes("redir_tok=xyz") || !body4.includes("session=temp_abc")) return 5;

				return 0;
			})()
		`,
	}
	if err := st.CreateTask(&task1); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	log1, err := r.RunTask(context.Background(), task1.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 1: %v", err)
	}
	if log1.Status != "success" {
		t.Fatalf("expected task1 success, got %+v (seen=%v)", log1, seenCookies)
	}

	// Second task execution must start with a fresh CookieJar seeded only from CookieSource.
	task2 := store.Task{
		Name:      "JS CookieJar Fresh Execution",
		TaskType:  "js",
		ProfileID: p.ID,
		Script: `
			(async () => {
				const res = await fetch("` + srv.URL + `/check-initial");
				const body = await res.text();
				if (body !== "sid=cookie_from_profile") {
					console.log("unexpected cookie:", body);
					return 1;
				}
				return 0;
			})()
		`,
	}
	if err := st.CreateTask(&task2); err != nil {
		t.Fatal(err)
	}

	log2, err := r.RunTask(context.Background(), task2.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 2: %v", err)
	}
	if log2.Status != "success" {
		t.Fatalf("expected task2 success with fresh jar, got %+v", log2)
	}
}

func TestJSTaskAsyncIIFE(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	p := profiles[0]
	r := NewRunner(st, nil)

	cases := []struct {
		name        string
		script      string
		wantStatus  string
		wantMsgPart string
	}{
		{
			name:       "top-level await and return 0",
			script:     "const v = await Promise.resolve(0);\nreturn v;",
			wantStatus: "success",
		},
		{
			name:       "top-level await and early non-zero return",
			script:     "const ok = await Promise.resolve(false);\nif (!ok) return 2;\nreturn 0;",
			wantStatus: "failed",
		},
		{
			name:       "trailing single-line comment with utf8",
			script:     "// 第一行注释\nconst msg = '你好';\n0 // 末尾注释",
			wantStatus: "success",
		},
		{
			name:       "this is bound to globalThis",
			script:     "return this === globalThis ? 0 : 1;",
			wantStatus: "success",
		},
		{
			name:        "line number preserved on syntax error",
			script:      "const a = 1;\nconst b = ;",
			wantStatus:  "failed",
			wantMsgPart: "2:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := store.Task{
				Name:      tc.name,
				TaskType:  "js",
				ProfileID: p.ID,
				Script:    tc.script,
			}
			if err := st.CreateTask(&task); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			logEntry, err := r.RunTask(context.Background(), task.ID, "test")
			if err != nil {
				t.Fatalf("RunTask: %v", err)
			}
			if logEntry.Status != tc.wantStatus {
				t.Fatalf("got status %q (msg=%q), want %q", logEntry.Status, logEntry.Message, tc.wantStatus)
			}
			if tc.wantMsgPart != "" && !strings.Contains(logEntry.Message, tc.wantMsgPart) {
				t.Fatalf("expected message %q to contain %q", logEntry.Message, tc.wantMsgPart)
			}
		})
	}
}

func TestJSFetchSanitizesHeaderNewlines(t *testing.T) {
	var gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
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
		Name:      "Fetch Header Newline",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script: `
			(async () => {
				const res = await fetch("` + srv.URL + `", {
					method: "GET",
					headers: { "referer": "https://cnlang.org/forum-40-1.html\n" }
				});
				return res.status === 200 ? 0 : 1;
			})()
		`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected success, got %+v", logEntry)
	}
	if gotReferer != "https://cnlang.org/forum-40-1.html" {
		t.Fatalf("expected sanitized Referer header, got %q", gotReferer)
	}
}

func TestJSTaskCachedCookieIgnoresExpirationAndRespectsDelete(t *testing.T) {
	var seenCookies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookies = append(seenCookies, r.URL.Path+":"+r.Header.Get("Cookie"))
		switch r.URL.Path {
		case "/step1":
			// Delete sid for this session via Set-Cookie Max-Age=0
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "", Path: "/", MaxAge: -1})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("step1"))
		case "/step2":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(r.Header.Get("Cookie")))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Unreachable CloudCookie server: only succeeds if cached cookies are used.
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
		t.Fatalf("ListProfiles: %v", err)
	}
	p := profiles[0]
	p.DefaultCookieSourceID = &cs.ID
	if err := st.UpdateProfile(&p); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:        "JS Cached Cookie Expiration",
		TaskType:    "js",
		ProfileID:   p.ID,
		CacheCookie: true,
		Script: `
			(async () => {
				const r1 = await fetch("` + srv.URL + `/step1");
				if (r1.status !== 200) return 1;
				const r2 = await fetch("` + srv.URL + `/step2");
				const b2 = await r2.text();
				if (b2 !== "keep=yes") {
					console.log("expected only keep=yes after Set-Cookie deletion, got:", b2);
					return 2;
				}
				return 0;
			})()
		`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	// Both cached cookies have expirationDate in the past (1000).
	cachedJSON := `{"cookies":{"127.0.0.1":[` +
		`{"name":"sid","value":"expired_but_cached","domain":"127.0.0.1","path":"/","expirationDate":1000},` +
		`{"name":"keep","value":"yes","domain":"127.0.0.1","path":"/","expirationDate":1000}` +
		`]}}`
	if err := st.SetTaskCookieCache(task.ID, cs.ID, cachedJSON); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)
	log1, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 1: %v", err)
	}
	if log1.Status != "success" {
		t.Fatalf("expected run 1 success, got %+v (seen=%v)", log1, seenCookies)
	}
	if len(seenCookies) < 2 || !strings.Contains(seenCookies[0], "sid=expired_but_cached") || !strings.Contains(seenCookies[0], "keep=yes") {
		t.Fatalf("expected step1 to receive both expired cached cookies, got %v", seenCookies)
	}

	// Second run must still seed sid from the task's cached cookies (deletion was session-scoped).
	seenCookies = nil
	log2, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 2: %v", err)
	}
	if log2.Status != "success" {
		t.Fatalf("expected run 2 success, got %+v (seen=%v)", log2, seenCookies)
	}
	if len(seenCookies) < 2 || !strings.Contains(seenCookies[0], "sid=expired_but_cached") {
		t.Fatalf("expected run 2 step1 to still receive sid from cache, got %v", seenCookies)
	}
}

func TestJSTaskReturnObjectUpdateEnvAndCookies(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	var (
		mu          sync.Mutex
		runCount    int
		seenCookies []string
		seenTokens  []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		runCount++
		seenCookies = append(seenCookies, r.Header.Get("Cookie"))
		seenTokens = append(seenTokens, r.Header.Get("X-Token"))

		switch r.URL.Path {
		case "/step1":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "v1", Path: "/", HttpOnly: true})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok1"))
		case "/step2":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "v2", Path: "/"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok2"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok3"))
		}
	}))
	defer srv.Close()

	p := store.Profile{
		Name:       "js-state-profile",
		TLSProfile: "latest",
	}
	if err := st.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}

	script := `
const step = process.env.STEP || "1";
const path = step === "1" ? "/step1" : (step === "2" ? "/step2" : "/step3");
await fetch(process.env.URL + path, {
  headers: { "X-Token": process.env.TOKEN || "" }
});
if (step === "1") {
  return {
    update_env: { TOKEN: "tok_2", STEP: "2" },
    update_cookies: true
  };
}
if (step === "2") {
  return {
    exit_status: 2,
    update_env: { TOKEN: "tok_3", STEP: "3" },
    update_cookies: true
  };
}
return { exit_status: 0 };
`
	task := store.Task{
		Name:        "js-return-object-test",
		TaskType:    "js",
		ProfileID:   p.ID,
		URL:         srv.URL,
		Script:      script,
		Env:         "TOKEN=tok_1\nKEEP=yes\n",
		CacheCookie: true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	origUpdatedAt := task.UpdatedAt

	r := NewRunner(st, nil)

	// Run 1: exit_status omitted -> defaults to 0 (success), updates env & cookies.
	time.Sleep(5 * time.Millisecond)
	log1, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 1: %v", err)
	}
	if log1.Status != "success" {
		t.Fatalf("expected run 1 success, got %+v", log1)
	}
	csID, _, stale, err := st.GetTaskCookieCache(task.ID)
	if err != nil || csID != -1 || stale {
		t.Fatalf("after run 1 expected csID=-1 stale=false, got csID=%d stale=%v err=%v", csID, stale, err)
	}
	gotTask, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotTask.UpdatedAt.After(origUpdatedAt) {
		t.Fatalf("expected updated_at advanced (%v -> %v)", origUpdatedAt, gotTask.UpdatedAt)
	}
	env1, err := store.ParseDotEnv(gotTask.Env)
	if err != nil {
		t.Fatal(err)
	}
	if env1["TOKEN"] != "tok_2" || env1["STEP"] != "2" || env1["KEEP"] != "yes" {
		t.Fatalf("unexpected env after run 1: %+v", env1)
	}

	// Run 2: receives sid=v1 & TOKEN=tok_2, returns exit_status=2 (failed) with update_env & update_cookies=true.
	log2, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 2: %v", err)
	}
	if log2.Status != "failed" {
		t.Fatalf("expected run 2 failed, got %+v", log2)
	}
	csID, _, stale, err = st.GetTaskCookieCache(task.ID)
	if err != nil || csID != -1 || stale {
		t.Fatalf("after run 2 expected csID=-1 stale=false even on failure, got csID=%d stale=%v err=%v", csID, stale, err)
	}

	// Run 3: receives updated sid=v2 & TOKEN=tok_3, returns exit_status=0.
	log3, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask 3: %v", err)
	}
	if log3.Status != "success" {
		t.Fatalf("expected run 3 success, got %+v", log3)
	}

	mu.Lock()
	defer mu.Unlock()
	if runCount != 3 {
		t.Fatalf("expected 3 HTTP requests, got %d", runCount)
	}
	if seenTokens[0] != "tok_1" || seenTokens[1] != "tok_2" || seenTokens[2] != "tok_3" {
		t.Fatalf("unexpected token sequence: %v", seenTokens)
	}
	if seenCookies[0] != "" || !strings.Contains(seenCookies[1], "sid=v1") || !strings.Contains(seenCookies[2], "sid=v2") {
		t.Fatalf("unexpected cookie sequence: %v", seenCookies)
	}
}

func TestJSTaskClearCookies(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	var (
		mu          sync.Mutex
		seenCookies []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenCookies = append(seenCookies, r.Header.Get("Cookie"))
		mu.Unlock()
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "fresh_1", Path: "/"})
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	p := store.Profile{
		Name:       "js-clear-cookie-profile",
		TLSProfile: "latest",
	}
	if err := st.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:      "js-clear-cookie-test",
		TaskType:  "js",
		ProfileID: p.ID,
		URL:       srv.URL,
		Script: `
const mode = process.env.MODE || "login";
await fetch(process.env.URL + "/" + mode);
if (mode === "login") {
  return { update_env: { MODE: "clear" }, update_cookies: true };
}
if (mode === "clear") {
  return { exit_status: 1, update_env: { MODE: "after_clear" }, update_cookies: true, clear_cookies: true };
}
return 0;
`,
		CacheCookie: true,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, nil)

	// Run 1: login & save cookie
	log1, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil || log1.Status != "success" {
		t.Fatalf("run 1 failed: log=%+v err=%v", log1, err)
	}
	got1, _ := st.GetTask(task.ID)
	csID, cachedJSON, stale, err := st.GetTaskCookieCache(task.ID)
	if err != nil || csID != -1 || cachedJSON == "" || stale {
		t.Fatalf("expected saved self cookie after run 1, got csID=%d json=%q stale=%v err=%v", csID, cachedJSON, stale, err)
	}

	// Run 2: clear_cookies: true (takes precedence over update_cookies: true)
	time.Sleep(5 * time.Millisecond)
	log2, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil || log2.Status != "failed" {
		t.Fatalf("expected run 2 failed, got log=%+v err=%v", log2, err)
	}
	got2, _ := st.GetTask(task.ID)
	if !got2.UpdatedAt.After(got1.UpdatedAt) {
		t.Fatalf("expected updated_at advanced after clear_cookies (%v -> %v)", got1.UpdatedAt, got2.UpdatedAt)
	}
	csID, cachedJSON, stale, err = st.GetTaskCookieCache(task.ID)
	if err != nil || csID != 0 || cachedJSON != "" || stale {
		t.Fatalf("expected cleared cookie cache (csID=0, json=''), got csID=%d json=%q stale=%v err=%v", csID, cachedJSON, stale, err)
	}

	// Run 3: no cached cookie should be sent
	log3, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil || log3.Status != "success" {
		t.Fatalf("run 3 failed: log=%+v err=%v", log3, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenCookies) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(seenCookies))
	}
	if seenCookies[0] != "" || !strings.Contains(seenCookies[1], "sid=fresh_1") || seenCookies[2] != "" {
		t.Fatalf("unexpected cookie sequence: %v", seenCookies)
	}
}

func TestJSFetchDecompressesGzipResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("expected Accept-Encoding to include gzip, got %q", r.Header.Get("Accept-Encoding"))
		}
		if r.Header.Get("Sec-Ch-Ua-Platform") != `"Windows"` {
			t.Errorf("expected Sec-Ch-Ua-Platform Windows, got %q", r.Header.Get("Sec-Ch-Ua-Platform"))
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write([]byte(`{"hello":"world"}`))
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
	r := NewRunner(st, nil)
	task := store.Task{
		Name:      "js-gzip-fetch",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Enabled:   true,
		Script: `
			const resp = await fetch(` + "`" + srv.URL + "`" + `);
			const data = await resp.json();
			if (data.hello !== "world") {
				throw new Error("unexpected payload: " + JSON.stringify(data));
			}
			return 0;
		`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil || logEntry.Status != "success" {
		t.Fatalf("expected success, got log=%+v err=%v", logEntry, err)
	}
}

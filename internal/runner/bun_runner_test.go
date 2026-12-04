package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/sagan/qdgo/internal/notify"
	"github.com/sagan/qdgo/internal/store"
)

func TestExtractJSDependencies(t *testing.T) {
	script := `
// import ignored from 'commented-out';
/* require('block-commented') */
import fs from 'fs';
import path from 'node:path';
import { Database } from 'bun:sqlite';
import localMod from './local.js';
import puppeteer from 'puppeteer-core';
import { Foo } from '@scope/pkg/sub/path';
import 'side-effect-pkg';
const axios = require("axios");
const lodashGet = await import('lodash/get');
`
	got := extractJSDependencies(script)
	want := []string{"@scope/pkg", "axios", "lodash", "puppeteer-core", "side-effect-pkg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extractJSDependencies() = %v, want %v", got, want)
	}
}

func TestWrapBunUserScript(t *testing.T) {
	script := `import puppeteer from 'puppeteer-core';
import {
  a,
  b
} from 'some-lib';

const x = await Promise.resolve(42);
console.log("x=", x);
return { exit_status: 0, update_env: { TOKEN: "abc" } };`

	wrapped := wrapBunUserScript(script)
	if !strings.HasPrefix(wrapped, "import puppeteer from 'puppeteer-core';\nimport {\n  a,\n  b\n} from 'some-lib';\nexport default async function __qdgoMain() {\n") {
		t.Fatalf("unexpected wrapped script:\n%s", wrapped)
	}
	if !strings.Contains(wrapped, `return { exit_status: 0, update_env: { TOKEN: "abc" } };`) {
		t.Fatalf("wrapped script missing body return:\n%s", wrapped)
	}

	alreadyExported := "import x from 'y';\nexport default async function() { return 0; }\n"
	if got := wrapBunUserScript(alreadyExported); got != alreadyExported {
		t.Fatalf("expected script with export default to remain unchanged, got:\n%s", got)
	}

	iifeScript := `import puppeteer from 'puppeteer-core';
(async () => {
  console.log("start");
  await Promise.resolve();
  return 0;
})();`
	wrappedIIFE := wrapBunUserScript(iifeScript)
	if !strings.Contains(wrappedIIFE, "export default async function __qdgoMain() {\nreturn (async () => {") {
		t.Fatalf("expected trailing async IIFE to be returned, got:\n%s", wrappedIIFE)
	}

	stmtThenIIFE := `import puppeteer from 'puppeteer-core';
const url = process.env.URL;
(async () => {
  console.log(url);
  return 0;
})();`
	wrappedStmtIIFE := wrapBunUserScript(stmtThenIIFE)
	if !strings.Contains(wrappedStmtIIFE, "const url = process.env.URL;\nreturn (async () => {") {
		t.Fatalf("expected trailing async IIFE after statement to be returned, got:\n%s", wrappedStmtIIFE)
	}

	modernIIFE := `import puppeteer from 'puppeteer-core';
(async () => {
  console.log(import.meta.url);
  return 0;
})();`
	wrappedModernIIFE := wrapBunUserScript(modernIIFE)
	if !strings.Contains(wrappedModernIIFE, "export default async function __qdgoMain() {\nreturn (async () => {") {
		t.Fatalf("expected modern ES trailing async IIFE to be returned via fallback, got:\n%s", wrappedModernIIFE)
	}
}

func TestBunReleaseAssetName(t *testing.T) {
	cases := []struct {
		goos   string
		goarch string
		musl   bool
		want   string
	}{
		{"linux", "amd64", true, "bun-linux-x64-musl.zip"},
		{"linux", "amd64", false, "bun-linux-x64.zip"},
		{"linux", "arm64", true, "bun-linux-aarch64-musl.zip"},
		{"linux", "arm64", false, "bun-linux-aarch64.zip"},
		{"darwin", "arm64", false, "bun-darwin-aarch64.zip"},
	}
	for _, tc := range cases {
		got, err := BunReleaseAssetName(tc.goos, tc.goarch, tc.musl)
		if err != nil {
			t.Fatalf("BunReleaseAssetName(%s, %s, %v) unexpected err: %v", tc.goos, tc.goarch, tc.musl, err)
		}
		if got != tc.want {
			t.Fatalf("BunReleaseAssetName(%s, %s, %v) = %q, want %q", tc.goos, tc.goarch, tc.musl, got, tc.want)
		}
	}
}

func TestEvalAnyReturnValueLocalStorageFlags(t *testing.T) {
	ret := evalAnyReturnValue(map[string]any{
		"exit_status":         0,
		"update_local_storage": true,
		"clear_local_storage":  false,
	})
	if !ret.Success || !ret.UpdateLocalStorage || ret.ClearLocalStorage {
		t.Fatalf("unexpected eval result: %+v", ret)
	}

	retClear := evalAnyReturnValue(map[string]any{
		"exit_status":          1,
		"update_local_storage": true,
		"clear_local_storage":  true,
	})
	if retClear.Success || !retClear.UpdateLocalStorage || !retClear.ClearLocalStorage {
		t.Fatalf("unexpected clear eval result: %+v", retClear)
	}
}

func TestDownloadBunAndDetect(t *testing.T) {
	asset, err := BunReleaseAssetName(runtime.GOOS, runtime.GOARCH, IsMuslLinux())
	if err != nil {
		t.Skipf("unsupported test platform: %v", err)
	}

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.Create("bun-dist/bun")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("#!/bin/sh\necho '1.2.3'\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+asset {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(zipBuf.Bytes())
	}))
	defer srv.Close()

	// Use a dedicated temp dataDir; if /usr/local/bin happens to be writable in test container,
	// avoid polluting it by testing installBunFromZipEntry -> dataDir/bin/bun or cleaning up if needed.
	dataDir := t.TempDir()
	// Check if /usr/local/bin/bun already exists so we don't overwrite a real binary.
	if _, statErr := os.Stat("/usr/local/bin/bun"); statErr == nil {
		t.Skip("skipping DownloadBun test because /usr/local/bin/bun exists")
	}

	info, err := DownloadBun(context.Background(), dataDir, srv.URL)
	if err != nil {
		t.Fatalf("DownloadBun failed: %v", err)
	}
	if info.Path == "/usr/local/bin/bun" {
		defer func() { _ = os.Remove("/usr/local/bin/bun") }()
	}
	if info.Version != "1.2.3" {
		t.Fatalf("expected version 1.2.3, got %q", info.Version)
	}
	resolved, err := ResolveBunBinary(info.Path, dataDir)
	if err != nil || resolved != info.Path {
		t.Fatalf("ResolveBunBinary(%q) = (%q, %v)", info.Path, resolved, err)
	}
}

func TestRunBunJSTaskWithMockBun(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dataDir := t.TempDir()
	binDir := filepath.Join(dataDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a mock bun binary in dataDir/bin/bun that supports:
	// --version, install, build _qdgo_runner.mjs --outfile task.js --target bun, and --cwd <dir> --env-file .env task.js
	mockBunPath := filepath.Join(binDir, "bun")
	mockBunScript := `#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
const args = process.argv.slice(2);

if (args[0] === "--version") {
  console.log("1.2.3-mock");
  process.exit(0);
}
if (args[0] === "install") {
  fs.mkdirSync(path.join(process.cwd(), "node_modules", "fake-pkg"), { recursive: true });
  fs.writeFileSync(path.join(process.cwd(), "node_modules", "fake-pkg", "index.js"), "export default 'ok-from-pkg';\n");
  process.exit(0);
}
if (args[0] === "build") {
  // Copy _qdgo_runner.mjs and _qdgo_user.mjs into task.js by simply referencing _qdgo_runner.mjs
  const runnerCode = fs.readFileSync(path.join(process.cwd(), "_qdgo_runner.mjs"), "utf8");
  fs.writeFileSync(path.join(process.cwd(), "task.js"), runnerCode);
  process.exit(0);
}
if (args[0] === "--cwd") {
  const cwd = args[1];
  const envPath = path.join(cwd, args[3]);
  const envLines = fs.readFileSync(envPath, "utf8").split(/\r?\n/);
  for (const line of envLines) {
    const idx = line.indexOf("=");
    if (idx > 0) {
      const k = line.slice(0, idx);
      let v = line.slice(idx + 1);
      if (v.startsWith('"') && v.endsWith('"')) {
        v = JSON.parse(v);
      }
      process.env[k] = v;
    }
  }
  const entry = path.join(cwd, args[4]);
  import(entry).catch((e) => {
    console.error(e);
    process.exit(1);
  });
}
`
	if err := os.WriteFile(mockBunPath, []byte(mockBunScript), 0o755); err != nil {
		t.Fatal(err)
	}

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "qdgo")
		_, _ = w.Write([]byte("hello-from-target"))
	}))
	defer targetSrv.Close()

	if err := st.SaveSettings(store.Settings{
		TelegramNotifyMode: "on_failure",
		BrowserCDPURL:      "http://127.0.0.1:9222",
		BunPath:            mockBunPath,
		LogRetentionDays:   31,
	}); err != nil {
		t.Fatal(err)
	}

	prof := store.Profile{Name: "default", TLSProfile: "chrome_146"}
	if err := st.CreateProfile(&prof); err != nil {
		t.Fatal(err)
	}

	task := store.Task{
		Name:        "bun-test",
		TaskType:    "js",
		FullRuntime: true,
		ProfileID:   prof.ID,
		URL:         targetSrv.URL,
		Script: `
import pkgVal from 'fake-pkg';
const res = await fetch(process.env.URL);
const text = await res.text();
console.log("pkg=" + pkgVal + " body=" + text + " cdp=" + process.env.CDP_URL);
return { exit_status: 0, update_env: { LAST_BODY: text } };
`,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st, notify.NewTelegramNotifier())
	r.SetDataDir(dataDir)

	logEntry, err := r.RunTask(context.Background(), task.ID, "manual")
	if err != nil {
		t.Fatalf("RunTask failed: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("expected status success, got %q (msg=%q, snippet=%q)", logEntry.Status, logEntry.Message, logEntry.ResponseSnippet)
	}
	if logEntry.HTTPStatus != 200 {
		t.Fatalf("expected HTTPStatus 200, got %d", logEntry.HTTPStatus)
	}
	if !strings.Contains(logEntry.ResponseSnippet, "pkg=ok-from-pkg body=hello-from-target cdp=http://127.0.0.1:") {
		t.Fatalf("unexpected snippet: %q", logEntry.ResponseSnippet)
	}

	updatedTask, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updatedTask.Env, "LAST_BODY=hello-from-target") {
		t.Fatalf("expected update_env to persist LAST_BODY, got env=%q", updatedTask.Env)
	}
}

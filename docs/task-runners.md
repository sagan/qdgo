# Task Runners

`qdgo` supports two primary task types—`url` and `js`—with optional **Real Browser** (`real_browser`) and **Full Runtime / Bun** (`full_runtime`) execution modes.

---

## 1. `url` Tasks (HTTP & Real Browser)

`url` tasks send a single HTTP request (or load a page in a real browser) and validate the response against an optional **Assertion** or inline success criteria (`success_status_codes`, `success_keyword`, `failure_keyword`).

- **Variable Substitution**: `url`, `body`, and `headers` support `$VAR` / `${VAR}` (`envsubst`) expansion using the effective environment variables (Profile `Env` merged with task-level `.env` overrides).
- **TLS Fingerprinting**: Requests use [`tls-client`](https://github.com/bogdanfinn/tls-client) with the Profile's TLS/HTTP2 preset, `User-Agent`, `Accept-Language`, custom headers, and optional proxy.
- **Real Browser Mode (`real_browser: true`)**: Available on `url` tasks when a **Browser CDP URL** is configured in **Settings → Runtime**. Instead of `tls-client`, `qdgo` drives a real Chromium/Chrome browser via Chrome DevTools Protocol (CDP). See [Browser & OCR](browser-and-ocr.md) for details.

---

## 2. `js` Tasks (Embedded Goja Engine)

By default (`full_runtime: false`), `js` tasks execute inside an embedded pure-Go JavaScript engine ([`goja`](https://github.com/dop251/goja)) with zero external runtime dependencies.

### Built-in Globals & APIs

- `fetch(url, init?)`: Routed through `qdgo`'s `tls-client` engine with the Profile's TLS fingerprint, default headers, proxy, and an isolated per-run in-memory `CookieJar`.
  - `Set-Cookie` responses automatically update the jar for subsequent `fetch()` calls in the same run (unless a call explicitly sets a `Cookie` header).
- **Web APIs**: `URL`, `URLSearchParams`, `Headers`, `TextEncoder`, `TextDecoder`, `btoa`, `atob`, `setTimeout`, `clearTimeout`, `console`.
- **Web Crypto API**: `crypto.getRandomValues`, `crypto.randomUUID`, `crypto.subtle`.
- **Environment & Context**:
  - `process.env` (and `env`): Merged Profile `Env` + task `.env` overrides, plus `URL` (resolved task URL if set), `OCR_URL` (per-run local OCR endpoint), and `CDP_URL` (when configured).
  - `profile` and `task` metadata objects.
- **Top-level `await` & `return`**: Supported via an automatic async IIFE wrapper (writing an explicit `(async () => { ... })()` is still recommended for portability).

### Return Value Conventions

A `js` task can return:
- `0` / `undefined` (or resolve): task **succeeds**.
- Non-zero number (or throw/reject): task **fails**.
- An object for state persistence:
  ```js
  return {
    exit_status: 0,           // defaults to 0
    update_env: { TOKEN: "abc" }, // merges key/value pairs into the task's env
    update_cookies: true,     // persists cookies from fetch()-visited URLs into the task's cached cookies
    clear_cookies: false,     // clears cached cookies so the next run reloads from Cookie Source
  };
  ```

---

## 3. Full Runtime (`full_runtime: true`, Bun)

When `full_runtime` is enabled (on a Task or inherited from a JS Template), `qdgo` executes the script using **Bun** instead of the embedded `goja` engine.

### Capabilities

- **Full npm Ecosystem**: `import` or `require` any npm package (e.g. `import puppeteer from "puppeteer-core";`). `qdgo` automatically detects non-builtin dependencies, installs them into `<data-dir>/tasks/<id>` (or `<data-dir>/templates/<id>` for template-backed tasks), bundles with `bun build --target=bun`, and executes `task.js`.
- **Polyfilled `fetch()`**: `fetch()` in Full Runtime is bridged to `qdgo`'s backend `tls-client` HTTP engine, preserving TLS fingerprinting, Profile proxy, headers, and per-run `CookieJar` / `update_cookies` support.
- **Virtual CDP Proxy (`process.env.CDP_URL`)**: When a Browser CDP URL is configured, `qdgo` starts a per-run local Virtual CDP Proxy and exposes its URL as `process.env.CDP_URL`. Connecting `puppeteer-core` or Playwright to `process.env.CDP_URL` automatically isolates the task in its own `BrowserContext` and injects the Profile's proxy, `User-Agent`, headers, and cookies.
- **AI OCR (`process.env.OCR_URL`)**: Points to the per-run local OCR service backed by the configured multimodal LLM.
- **`.env` Injection**: `qdgo` writes a `.env` file in the task's working directory containing merged env vars, `CDP_URL`, `OCR_URL`, `PROFILE_*`, and `TASK_*` variables.

### Recommended Script Structure (ES Module)

```js
import puppeteer from "puppeteer-core";

export default async function () {
  const browser = await puppeteer.connect({
    browserURL: process.env.CDP_URL,
    defaultViewport: null,
  });

  const [page] = await browser.pages();
  await page.goto(process.env.URL);
  console.log(await page.title());

  await browser.disconnect();
  return { exit_status: 0 };
}
```

### Installing / Configuring Bun

1. **Docker `:latest-full` image**: Pull `ghcr.io/sagan/qdgo:latest-full`, which comes with Bun pre-installed (`INSTALL_BUN=true`).
2. **Auto-detect or Download in UI**: In **Settings → Runtime**, click **Detect Bun** (scans `PATH`, `/usr/local/bin/bun`, `/usr/bin/bun`, `~/.bun/bin/bun`, and `<data-dir>/bin/bun`) or **Download Bun** to fetch the official Bun release into `<data-dir>/bin/bun`.
3. **Manual Path**: Set `bun_path` in **Settings → Runtime** to a custom `bun` binary.

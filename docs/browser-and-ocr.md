# Real Browser, Virtual CDP Proxy & AI OCR

`qdgo` integrates with any Chromium-based browser exposing the Chrome DevTools Protocol (CDP) and any OpenAI-compatible multimodal LLM for CAPTCHA / image OCR.

---

## 1. Real Browser (`real_browser`)

For `url` tasks that require full JavaScript rendering, SPA hydration, or anti-bot tolerance, enable **Real Browser** on the task.

### Setup

1. Run a Chromium/Chrome instance with remote debugging enabled (e.g. `--remote-debugging-port=9222`), or a headless browser container.
2. Open **Settings → Runtime** and set **Browser CDP URL** (e.g. `http://127.0.0.1:9222` or a `ws://` debugger URL).
3. Click **Test CDP** to verify connectivity.

### How It Works

- On each run, `qdgo` connects to the upstream CDP endpoint and creates an isolated `BrowserContext` (`disposeOnDetach: true`), configured with the Profile's `proxy_url` (including proxy authentication if present).
- It injects matching cookies from the task's Cookie Source / cached cookies, applies the Profile's `User-Agent`, `Accept-Language`, and custom headers, and navigates to the resolved URL.
- For SPA pages, it waits for network idle before extracting the rendered response body and HTTP status code for **Assertion** evaluation.
- Note: `real_browser` is supported on `url` tasks. For `js` tasks, use `full_runtime: true` with `process.env.CDP_URL` (e.g. via `puppeteer-core`).

---

## 2. Virtual CDP Proxy (`CDP_URL`)

When a `js` task runs in **Full Runtime (Bun)** mode and a **Browser CDP URL** is configured, `qdgo` starts a per-run local HTTP + WebSocket **Virtual CDP Proxy** on `127.0.0.1` and passes its address as `process.env.CDP_URL`.

### What the Virtual CDP Proxy Does

- Exposes `/json/version`, `/json/list`, `/json`, and `/devtools/...` endpoints compatible with `puppeteer-core` and Playwright (`connectOverCDP`).
- Automatically isolates each task run in its own `BrowserContext`.
- Transparently injects the Profile's:
  - Proxy settings (`proxyServer` and proxy auth)
  - `User-Agent`, `Accept-Language`, and custom headers
  - Matching cookies from the task's Cookie Source / cached cookies
- Cleans up the `BrowserContext` and proxy listener automatically when the task finishes or times out.

---

## 3. Debug Mode & Screenshots

When **Debug Mode** is enabled on a task (or triggered via a debug run in the UI / `run_task` with `debug: true`):

- **Debug Logs**: Detailed HTTP request/response headers, body snippets, and CDP execution diagnostics are recorded in `task_logs.debug_log` and viewable in the Log Detail dialog.
- **Real Browser Screenshots**: In `real_browser` mode with debug enabled, `qdgo` captures a PNG screenshot (`Page.captureScreenshot`) before closing the browser context.
  - Screenshots are stored under `<data-dir>/screenshots/`.
  - Viewable directly in the Web UI (**Logs → Log Detail**) and via the API (`GET /api/v1/logs/{id}/screenshot`) or MCP (`get_task_log_screenshot`).
  - Automatically deleted from disk when logs are cleared or pruned by **Log Retention**.

---

## 4. AI-Powered OCR (`OCR_URL`)

Both standard (`goja`) and Full Runtime (`bun`) `js` tasks receive a per-run `process.env.OCR_URL` environment variable pointing to an ephemeral local HTTP service (with a per-run auth token embedded in the URL).

### Configuration

In **Settings → Runtime → AI / OCR**:
- **AI Base URL**: OpenAI-compatible API base URL (e.g. `https://api.openai.com/v1`)
- **AI API Token**: Bearer token
- **AI Model ID**: Multimodal vision model ID (use **List Models** and **Test Model** in Settings to verify)

### Usage in JS Tasks

Send a `POST` or `PUT` request to `process.env.OCR_URL` with the image in the body. Supported body formats:
- Image HTTP/HTTPS URL (plain text)
- Data URL (`data:image/png;base64,...`)
- Raw binary image bytes (`Uint8Array` / `ArrayBuffer`)
- Base64-encoded image string

The response is `text/plain` containing the recognized text:

```js
const imgRes = await fetch("https://example.com/captcha.png");
const buf = await imgRes.arrayBuffer();

const ocrRes = await fetch(process.env.OCR_URL, {
  method: "POST",
  body: buf,
});
const code = (await ocrRes.text()).trim();
console.log("CAPTCHA:", code);
```

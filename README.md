# qdgo

A self-hosted scheduled HTTP, JavaScript, and browser automation/check-in runner with an embedded Web UI, SQLite persistence, TLS fingerprinting, cookie management, AI-powered OCR, Telegram notifications, and a built-in MCP server. Inspired by [qd-today/qd](https://github.com/qd-today/qd).

<details>
<summary>Screenshot</summary>

![Tasks](./docs/screenshots/tasks.png)

</details>

## Highlights

- **Multiple Execution Engines**:
  - **HTTP (`url`)**: Customizable Chrome TLS/HTTP2 fingerprints (`tls-client`), proxies, headers, and reusable assertions.
  - **Embedded JS (`goja`)**: Zero-dependency JS runtime with `fetch()` (TLS-fingerprinted + per-run `CookieJar`), top-level `await`, Web Crypto, and timers.
  - **Full Runtime (`bun`)**: Run full ES Modules with automatic npm package installation (e.g. `puppeteer-core`), `fetch()` bridged to `qdgo`'s TLS/cookie/proxy engine, and a per-run **Virtual CDP Proxy**.
  - **Real Browser (`real_browser`)**: Drive Chromium/Chrome via Chrome DevTools Protocol (CDP) with isolated `BrowserContext`, proxy/cookie injection, SPA network-idle waiting, and debug screenshots.
- **Built-in AI OCR (`OCR_URL`)**: Ephemeral local OCR endpoint available to all JS tasks, backed by any OpenAI-compatible multimodal LLM.
- **Templates & QD HAR Importer**: Reusable JS templates with JSDoc `@param` form generation, plus built-in conversion for QD HAR / HAR 1.2 templates.
- **Cookies, Profiles & Envs**: Built-in SQLite Cookie Store, CloudCookie (with multi-slot auto-selection & rotation), per-task cookie caching, and reusable Profiles/Envs.
- **Reliable Scheduling & Queueing**: 5-field Cron with OpenBSD (`~`) and Jenkins (`H`) randomized tokens, bounded global task queue concurrency, automatic retries, saved filters, and configurable log/screenshot retention.
- **Embedded Web UI (PWA) & MCP Server**: React + Material UI frontend and Streamable HTTP MCP server (`/mcp`) compiled into a single static binary (`modernc.org/sqlite`, zero CGO).

## Quick Start

### Binary (Linux amd64 / arm64)

Download `qdgo-linux-amd64` or `qdgo-linux-arm64` from [GitHub Releases](https://github.com/sagan/qdgo/releases), make it executable, and run:

```sh
./qdgo
```

By default, the Web UI listens on `http://127.0.0.1:8171`. If no admin token is configured in SQLite, an ephemeral admin token is printed to `stderr` on startup.

### Docker

Pull and run the multi-arch image from GitHub Container Registry:

- `ghcr.io/sagan/qdgo:latest` — Lightweight image with the static `qdgo` binary.
- `ghcr.io/sagan/qdgo:latest-full` — Includes **Bun** pre-installed for `full_runtime` JS tasks.

```sh
docker run -d \
  --name qdgo \
  -p 8171:8171 \
  -v ./data:/var/lib/qdgo \
  ghcr.io/sagan/qdgo:latest
```

## CLI Flags & Environment Variables

| Flag                  | Environment Variable | Default          | Description                                                    |
| --------------------- | -------------------- | ---------------- | -------------------------------------------------------------- |
| `--listen`            | `QDGO_LISTEN`        | `127.0.0.1:8171` | HTTP listen address (Docker defaults to `0.0.0.0:8171`)        |
| `--data-dir`          | `QDGO_DATA_DIR`      | `/var/lib/qdgo`  | Directory for SQLite DB, lock file, screenshots, and Bun cache |
| `--version`           | —                    | —                | Print version and exit                                         |
| `--reset-admin-token` | —                    | —                | Generate and save a new random admin token, print it, and exit |

## Docs

| Document                                                       | Description                                                                                                         |
| -------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| [Task Runners](docs/task-runners.md)                           | `url` tasks, embedded `goja` JS runtime, Full Runtime (Bun), npm dependencies, and return conventions               |
| [Browser & AI OCR](docs/browser-and-ocr.md)                    | Real Browser (`real_browser`), Virtual CDP Proxy (`CDP_URL`), debug screenshots, and AI OCR (`OCR_URL`)             |
| [Templates & Cookies](docs/templates-and-cookies.md)           | Profiles, Cookie Store, CloudCookie slots, per-task cookie cache, Envs, Assertions, and QD HAR Importer             |
| [Scheduling & Operations](docs/scheduling-and-operations.md)   | Cron syntax, global queue concurrency, retries, saved filters, log retention, DB vacuum, and Telegram notifications |
| [MCP & Authentication](docs/mcp-and-api.md)                    | Built-in Streamable HTTP MCP server (`/mcp`), Admin & MCP tokens, and available MCP tools                           |
| [Deployment & Development](docs/deployment-and-development.md) | Docker Compose (`latest` / `latest-full`), building from source, and release workflow                               |

# qdgo

A self-hosted scheduled HTTP automation/check-in runner with an embedded web UI, SQLite persistence, TLS client fingerprinting, cookie management, Telegram notifications, and a built-in Model Context Protocol (MCP) server. Inspired by [qd-today/qd][].

## Features

- **Scheduled Tasks**: Cron-based task scheduler (`robfig/cron`) with manual trigger support and execution logs.
- **HTTP & JS Runner**: Execute HTTP requests with customizable TLS fingerprints (`tls-client`) or custom JavaScript workflows (`goja`), plus reusable assertions and environment variables.
- **Cookie & Profile Management**: Manage request profiles, built-in cookie stores (with header import), and CookieCloud sources.
- **Notifications**: Telegram bot notifications with test support.
- **Embedded Web UI**: React + Material UI single-page application embedded directly into the Go binary.
- **Built-in MCP Server**: Expose tasks, profiles, cookie sources, environment variables, assertions, logs, and settings over HTTP (`/mcp`).
- **Single Static Binary**: Pure-Go SQLite (`modernc.org/sqlite`), requiring no CGO or external database.

## Quick Start

### Binary (Linux amd64 / arm64)

Download `qdgo-linux-amd64` or `qdgo-linux-arm64` from [GitHub Releases](https://github.com/sagan/qdgo/releases), rename it to `qdgo` and make it executable, and run:

```sh
./qdgo
```

By default, the web UI listens on `http://127.0.0.1:8171` (The docker image qdgo listens on `0.0.0.0:8181`). If no admin token is configured in SQLite, an ephemeral admin token is printed to `stderr` on startup.

### Docker

Pull and run the multi-arch image from GitHub Container Registry:

Docker compose (with Traefik reverse proxy labels):

```yaml
services:
  cloudcookie:
    image: ghcr.io/sagan/qdgo:latest
    container_name: qdgo
    restart: unless-stopped
    ports:
      - "127.0.0.1:8171:8171"
    volumes:
      - ./data:/var/lib/qdgo
    labels:
      - "traefik.enable=true"
      - "traefik.http.routers.${COMPOSE_PROJECT_NAME}.rule=Host(`${DOMAIN:-qdgo.example.com}`)"
      - "traefik.http.routers.${COMPOSE_PROJECT_NAME}.entrypoints=websecure"
      - "traefik.http.routers.${COMPOSE_PROJECT_NAME}.tls=true"
      - "traefik.http.services.${COMPOSE_PROJECT_NAME}.loadbalancer.server.port=8171"
```

Docker run:

```bash
docker run -d \
  --name qdgo \
  -p 8171:8171 \
  -v ./data:/var/lib/qdgo \
  ghcr.io/sagan/qdgo:latest
```

## Configuration

### HTTP Server Flags & Environment Variables

| Flag                  | Environment Variable | Default          | Description                                                    |
| --------------------- | -------------------- | ---------------- | -------------------------------------------------------------- |
| `--listen`            | `QDGO_LISTEN`        | `127.0.0.1:8171` | HTTP listen address                                            |
| `--data-dir`          | `QDGO_DATA_DIR`      | `/var/lib/qdgo`  | Directory for SQLite database and instance lock file           |
| `--version`           | —                    | —                | Print version and exit                                         |
| `--reset-admin-token` | —                    | —                | Generate and save a new random admin token, print it, and exit |

### MCP Server

`qdgo` provides a Streamable HTTP MCP server endpoint at `/mcp` on the main HTTP server.

## Building from Source

Requirements:

- Go `1.27+`
- Node.js `24+` (with `npm`)

1. Build the frontend (required before building the Go binary, since `frontend/dist` is embedded):

   ```bash
   cd frontend
   npm ci
   npm run build
   cd ..
   ```

2. Build the backend binary:

   ```bash
   CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o qdgo .
   ```

### Building the Docker Image Locally

```bash
docker build -t qdgo:local .
```

## Releases

Pushing a tag matching `v*` (for example `git tag v0.1.0 && git push origin v0.1.0`) triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which:

1. Builds the frontend and cross-compiles `qdgo-linux-amd64` and `qdgo-linux-arm64`, publishing them to **GitHub Releases**.
2. Builds and pushes a multi-arch (`linux/amd64`, `linux/arm64`) Docker image to **GitHub Packages** (`ghcr.io/<owner>/qdgo`).

[qd-today/qd]: https://github.com/qd-today/qd

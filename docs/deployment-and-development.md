# Deployment & Development

## 1. Docker Images

Two multi-arch (`linux/amd64`, `linux/arm64`) image variants are published to GitHub Container Registry (`ghcr.io/sagan/qdgo`):

| Tag            | Contents                                                                    |
| -------------- | --------------------------------------------------------------------------- |
| `latest`       | Lightweight Alpine image with only the static `qdgo` binary                 |
| `latest-full`  | Same image with **Bun** pre-installed (`INSTALL_BUN=true`) for Full Runtime |

Both images:
- Listen on `0.0.0.0:8171` (`QDGO_LISTEN=0.0.0.0:8171`)
- Persist SQLite data, instance lock, screenshots, and Bun task/template workspaces in `/var/lib/qdgo` (`VOLUME /var/lib/qdgo`)

### Example `docker-compose.yml` (with IPv6 & Traefik)

```yaml
services:
  qdgo:
    image: ghcr.io/sagan/qdgo:latest # or ghcr.io/sagan/qdgo:latest-full for Bun
    container_name: qdgo
    restart: unless-stopped
    environment:
      - TZ=Asia/Shanghai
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
    networks:
      - app_net

networks:
  app_net:
    enable_ipv6: true
```

### Building the Docker Image Locally

```sh
# Standard image
docker build -t qdgo:local .

# Full image with Bun pre-installed
docker build --build-arg INSTALL_BUN=true -t qdgo:local-full .
```

---

## 2. Building from Source

Requirements:
- Go `1.27+`
- Node.js `24+` (with `npm`)

1. Build the embedded frontend (`frontend/dist` must exist before `go build`):

   ```sh
   cd frontend
   npm ci
   npm run build
   cd ..
   ```

2. Build the static Go binary (`modernc.org/sqlite` requires no CGO):

   ```sh
   CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o qdgo .
   ```

---

## 3. Releases

Pushing a tag matching `v*` (e.g. `git tag v0.1.0 && git push origin v0.1.0`) triggers [`.github/workflows/release.yml`](../.github/workflows/release.yml), which:
1. Builds the frontend and cross-compiles `qdgo-linux-amd64` and `qdgo-linux-arm64` via GoReleaser, publishing them to **GitHub Releases**.
2. Builds and pushes multi-arch (`linux/amd64`, `linux/arm64`) Docker images (`latest` and `latest-full`) to `ghcr.io/<owner>/qdgo`.

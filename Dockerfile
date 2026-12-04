FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend-builder
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend-builder /app/frontend/dist ./frontend/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/qdgo .

FROM alpine:3.24
ARG INSTALL_BUN=false
RUN apk add --no-cache ca-certificates tzdata \
    && mkdir -p /var/lib/qdgo \
    && if [ "$INSTALL_BUN" = "true" ]; then \
         apk add --no-cache libstdc++ libgcc \
         && apk add --no-cache --virtual .bun-deps curl unzip \
         && ARCH="$(uname -m)" \
         && case "$ARCH" in \
              x86_64) BUN_ARCH="x64" ;; \
              aarch64|arm64) BUN_ARCH="aarch64" ;; \
              *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;; \
            esac \
         && curl -fsSL "https://github.com/oven-sh/bun/releases/latest/download/bun-linux-${BUN_ARCH}-musl.zip" -o /tmp/bun.zip \
         && unzip -j /tmp/bun.zip "*/bun" -d /usr/local/bin \
         && chmod +x /usr/local/bin/bun \
         && rm -f /tmp/bun.zip \
         && apk del .bun-deps \
         && bun --version; \
       fi
COPY --from=backend-builder /out/qdgo /usr/local/bin/qdgo
VOLUME /var/lib/qdgo
ENV QDGO_LISTEN=0.0.0.0:8171
EXPOSE 8171
ENTRYPOINT ["/usr/local/bin/qdgo"]

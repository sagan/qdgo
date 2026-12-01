FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend-builder /app/frontend/dist ./frontend/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/qdgo .

FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata \
    && mkdir -p /var/lib/qdgo
COPY --from=backend-builder /out/qdgo /usr/local/bin/qdgo
VOLUME /var/lib/qdgo
ENV QDGO_LISTEN=0.0.0.0:8171
EXPOSE 8171
ENTRYPOINT ["/usr/local/bin/qdgo"]

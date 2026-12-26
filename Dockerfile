# Stage 1: Build administration dashboard (React / TypeScript / Vite)
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Build Go server and CLI binaries (zero external Go dependencies)
FROM golang:1.24-alpine AS go-builder
WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY benchmarks/ ./benchmarks/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/cachex-server ./cmd/cachex-server \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/cachex-cli ./cmd/cachex-cli

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21
RUN addgroup -S cachex && adduser -S -G cachex cachex \
 && mkdir -p /app/web/dist /data \
 && chown -R cachex:cachex /app /data

WORKDIR /app
COPY --from=go-builder /out/cachex-server /usr/local/bin/cachex-server
COPY --from=go-builder /out/cachex-cli /usr/local/bin/cachex-cli
COPY --from=web-builder /src/web/dist /app/web/dist
COPY configs/cachex.json /app/configs/cachex.json

USER cachex:cachex
VOLUME ["/data"]
EXPOSE 6380 6381

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
  CMD /usr/local/bin/cachex-cli -host 127.0.0.1 -port 6380 PING | grep -q PONG || exit 1

ENTRYPOINT ["/usr/local/bin/cachex-server"]
CMD ["-config", "/app/configs/cachex.json"]

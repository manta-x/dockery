# Build the same statically linked program shipped as the native executable.
FROM --platform=$BUILDPLATFORM node:24-alpine AS ui-builder
ARG APP_VERSION
ENV APP_VERSION=${APP_VERSION}
WORKDIR /ui
RUN test -n "$APP_VERSION" && npm install -g pnpm@9
COPY apps/web-ui/package.json apps/web-ui/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY apps/web-ui ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS binary-builder
ARG APP_VERSION
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY apps/api/go.mod apps/api/go.sum ./
COPY apps/api ./
COPY --from=ui-builder /ui/dist ./internal/web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly \
    -tags dockery_ui -ldflags="-s -w -X main.Version=$APP_VERSION" -o /out/dockery ./cmd/api

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=binary-builder /out/dockery /usr/local/bin/dockery
ENV DOCKERY_DATA_DIR=/data DOCKERY_LISTEN=0.0.0.0:5000 DOCKERY_PUBLIC_URL=http://localhost:6000
EXPOSE 5000
VOLUME /data
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:5000/readyz >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/usr/local/bin/dockery"]

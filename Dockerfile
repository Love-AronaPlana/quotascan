# The base images are build arguments so the build can be pointed at a mirror
# or a locally cached image on a restricted network, without editing this file.
# docker-compose.yml passes QUOTASCAN_GO_IMAGE and QUOTASCAN_RUNTIME_IMAGE.
ARG GO_IMAGE=golang:1.26.12-alpine
ARG RUNTIME_IMAGE=alpine:3.23
ARG NODE_IMAGE=node:24-alpine

# ---- web ----
# The dashboard is a React application built with Vite. Its output is
# embedded into the Go binary, so it has to exist before the Go build.
FROM ${NODE_IMAGE} AS web

# Override with --build-arg NPM_REGISTRY=https://registry.npmmirror.com when
# the default registry is unreachable.
ARG NPM_REGISTRY=https://registry.npmjs.org
ENV NPM_CONFIG_REGISTRY=${NPM_REGISTRY}

WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY web/ ./
RUN npm run build

# ---- build ----
FROM ${GO_IMAGE} AS build

# The default mirror matches a China-based network. Override with
# --build-arg GOPROXY=https://proxy.golang.org,direct when building elsewhere.
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}
ENV CGO_ENABLED=0

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The freshly built assets replace the copy that is committed to the
# repository, so a stale bundle can never reach an image. Vite writes to
# ../internal/server/web/dist relative to /web, which is /internal/... in the
# web stage.
COPY --from=web /internal/server/web/dist ./internal/server/web/dist
ARG VERSION=dev
# timetzdata embeds the timezone database, so the runtime image needs neither
# the tzdata package nor network access at build time.
RUN go build -trimpath \
    -tags timetzdata \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/quotascan ./cmd/quotascan

# ---- runtime ----
FROM ${RUNTIME_IMAGE}

RUN adduser -D -u 10001 -h /app quotascan \
    && mkdir -p /data \
    && chown quotascan:quotascan /data

ENV TZ=Asia/Shanghai \
    QUOTASCAN_ADDR=0.0.0.0:8080 \
    QUOTASCAN_DATA_DIR=/data

COPY --from=build /out/quotascan /usr/local/bin/quotascan

USER quotascan
WORKDIR /app
VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/quotascan"]

# Runtime image for `make docker` (spec §7.8's build contract): three
# stages — dashboard build, Go embedui build, slim runtime carrying the
# binary plus the docker CLI it shells out to. The container image assets
# under assets/ are NOT this file: they are the sandbox image the tool
# builds at runtime (go:embed'ed in assets/embed.go).

FROM node:22-bookworm AS web
# Node's built-in fetch (corepack/pnpm) ignores proxy env vars unless this
# is set; it is a no-op when no proxy is configured.
ENV NODE_USE_ENV_PROXY=1
RUN npm install -g pnpm@10.34.9
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.26.0-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The embedui tag embeds web/dist (web/embed.go), so the dashboard must
# exist before go build — same order as `make build`.
COPY --from=web /src/web/dist ./web/dist
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
# -gcflags="all=-l" disables inlining to reduce binary size (small runtime cost).
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -tags=embedui -gcflags="all=-l" \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
    -o /out/app-sandbox ./cmd/app-sandbox

FROM debian:bookworm-slim
# ca-certificates for readiness/HTTPS, docker CLI because every docker
# interaction is `exec.Command("docker", ...)` (internal/docker).
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates docker.io \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/app-sandbox /usr/local/bin/app-sandbox
ENTRYPOINT ["app-sandbox"]

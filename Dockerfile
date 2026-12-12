# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27.4 AS build
WORKDIR /src
ARG APP_VERSION=dev
ARG TARGETOS
ARG TARGETARCH

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
  go build -ldflags "-X main.version=${APP_VERSION}" -o /out/eve-threat-server .

FROM debian:bookworm-slim
WORKDIR /app
ARG APP_VERSION=dev
ENV ETS_VERSION=${APP_VERSION}

# The upgrade pulls in Debian security fixes for packages already in the base
# image; the bookworm-slim tag is only rebuilt every few weeks.
RUN set -eux; \
  apt-get update; \
  DEBIAN_FRONTEND=noninteractive apt-get upgrade -y; \
  apt-get install -y --no-install-recommends ca-certificates curl; \
  rm -rf /var/lib/apt/lists/*; \
  groupadd --system --gid 10001 ets; \
  useradd --system --uid 10001 --gid 10001 --home-dir /app --shell /usr/sbin/nologin ets; \
  chown -R ets:ets /app

COPY --from=build --chown=ets:ets /out/eve-threat-server /usr/local/bin/eve-threat-server
COPY --chown=ets:ets static ./static

USER ets
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD addr="${ETS_ADDR:-:8080}"; curl -fsS "http://localhost:${addr##*:}/healthz" || exit 1

CMD ["eve-threat-server"]

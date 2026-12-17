# The Go stage runs on the build machine and cross-compiles, so multi-arch builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /cypost .

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends chromium-headless-shell ca-certificates tini \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --uid 10001 cypost \
 && mkdir /data && chown cypost /data
COPY --from=build /cypost /usr/local/bin/cypost
USER cypost
# /data holds sender.json and the journal of created shipments: mount a volume here.
ENV CYPOST_HOME=/data \
    CYPOST_BROWSER=/usr/bin/chromium-headless-shell \
    CYPOST_BROWSER_FLAGS="--no-sandbox --disable-dev-shm-usage"
VOLUME /data
# Only used by "cypost server --host 0.0.0.0".
EXPOSE 8080
# tini reaps the browser's helper processes.
ENTRYPOINT ["tini", "--", "cypost"]

# The Go stage runs on the build machine and cross-compiles, so multi-arch builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /cypost .

# The command-line image: docker run ... cypost-cli create -f - < order.json
FROM debian:bookworm-slim AS cli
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
# tini reaps the browser's helper processes.
ENTRYPOINT ["tini", "--", "cypost"]

# The HTTP server image (docker build --target server): the same, started as "cypost server" on all interfaces.
# Configure it with the CYPOST_* variables, at least CYPOST_SERVER_TOKEN or a user and password.
FROM cli AS server
EXPOSE 8080
CMD ["server", "--host", "0.0.0.0", "--port", "8080"]

# Without --target, the command-line image.
FROM cli

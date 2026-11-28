# Sunlight sidecar image: a static binary on distroless (CA certificates for
# the Steam Web API, no shell).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/NicolasGuilloux/sunlight/internal/version.Version=$VERSION" \
    -o /out/sunlight ./cmd/sunlight && \
    mkdir -p /out/data /out/run/sunlight

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/sunlight /usr/local/bin/sunlight
# Pre-create the volume mount points owned by uid 1000 so fresh named
# volumes inherit that ownership.
COPY --from=build --chown=1000:1000 /out/data /data
COPY --from=build --chown=1000:1000 /out/run/sunlight /run/sunlight
USER 1000:1000
WORKDIR /data
# State (certificate, tokens, admin.json) lives in /data. Run the container
# with the uid/gid of the steam-headless user (PUID/PGID, 1000 by default) so
# it can read the Steam files and use the agent socket.
ENV SUNLIGHT_DATA_DIR=/data \
    SUNLIGHT_AGENT_SOCKET=/run/sunlight/agent.sock \
    SUNLIGHT_EXPORT_BINARY=/run/sunlight/sunlight \
    SUNLIGHT_CONTROL_SOCKET=/run/sunlight/control.sock \
    HOME=/home/default
VOLUME ["/data"]
EXPOSE 47900/tcp 47901/tcp
ENTRYPOINT ["/usr/local/bin/sunlight"]
CMD ["serve"]

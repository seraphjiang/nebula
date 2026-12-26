# syntax=docker/dockerfile:1
# Nebula: one static binary in a distroless, non-root image.
#   docker build --build-arg VERSION=$(git describe --tags --always) -t nebula:local .
ARG GO_VERSION=1.27
ARG DISTROLESS=gcr.io/distroless/static-debian12:nonroot

FROM golang:${GO_VERSION} AS build
ARG VERSION=0.0.0-docker
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY api ./api
COPY cmd ./cmd
COPY core ./core
COPY schema ./schema
# Same flags as `make dist`: static, -trimpath, no VCS stamping, version from the build arg.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION}" -o /out/nebula ./cmd/nebula \
 && mkdir -p /out/data && chown -R 65532:65532 /out/data

FROM ${DISTROLESS}
COPY --from=build /out/nebula /nebula
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
# Inside a container the server must listen on all interfaces. Publish the port on loopback only unless a
# load balancer or reverse proxy fronts it. Authentication still has to be configured (see docs/AWS.md).
ENV NEBULA_HOME=/data NEBULA_DB=/data/nebula.db NEBULA_ADDR=0.0.0.0:8210
VOLUME /data
EXPOSE 8210
# distroless has no shell, curl or wget: the binary checks itself.
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/nebula", "healthcheck"]
ENTRYPOINT ["/nebula"]
CMD ["serve"]

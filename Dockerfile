# syntax=docker/dockerfile:1
# Nebula: one static binary in a distroless, non-root image.
#   docker build --build-arg VERSION=$(git describe --tags --always) -t nebula:local .
# R53-02: base images are pinned by digest (the multi-arch index, looked up from the registries on 2026-12-28). Dependabot's docker
# ecosystem proposes the bumps; update tag and digest together.
ARG DISTROLESS=gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

FROM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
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

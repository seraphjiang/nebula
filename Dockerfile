# syntax=docker/dockerfile:1
# Nebula: one static binary in a distroless, non-root image. Two targets (DIST-1, docs/RELEASING.md):
#   core      (default) the platform alone, no extension packages:  docker build --build-arg VERSION=$(git describe --tags --always) -t nebula:local .
#   allinone  the platform with every shipped extension compiled in as a signed tree: run `make dist-tree` first (it writes dist/tree), copy it to
#             cmd/nebula/allinone/tree (`dist/.host/nebula ext tree stage dist/tree cmd/nebula/allinone/tree`), then
#             docker build --target allinone --build-arg VERSION=... -t nebula:allinone .
# The web shell must be built before either (npm run build:shell): it is embedded from core/server/shellassets/dist, and the build refuses to go on without it.
# R53-02: base images are pinned by digest (the multi-arch index, looked up from the registries on 2026-12-28). Dependabot's docker
# ecosystem proposes the bumps; update tag and digest together.
ARG DISTROLESS=gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

FROM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS src
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY api ./api
COPY cmd ./cmd
COPY core ./core
COPY schema ./schema
COPY templates ./templates
# A build without the shell would ship a placeholder page.
RUN test -f core/server/shellassets/dist/index.html || { echo "the shell is not built: run npm run build:shell before docker build" >&2; exit 1; }

FROM src AS build-core
ARG VERSION=0.0.0-docker
ARG TARGETOS
ARG TARGETARCH
# Same flags as `make dist`: static, -trimpath, no VCS stamping, version from the build arg.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION}" -o /out/nebula ./cmd/nebula \
 && mkdir -p /out/data && chown -R 65532:65532 /out/data

FROM src AS build-allinone
ARG VERSION=0.0.0-docker
ARG TARGETOS
ARG TARGETARCH
RUN test -f cmd/nebula/allinone/tree/index.json || { echo "no extension tree: run make dist-tree and stage it into cmd/nebula/allinone/tree (see the top of this file)" >&2; exit 1; }
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false -tags allinone \
      -ldflags "-s -w -buildid= -X main.version=${VERSION}" -o /out/nebula ./cmd/nebula \
 && mkdir -p /out/data && chown -R 65532:65532 /out/data

FROM ${DISTROLESS} AS allinone
COPY --from=build-allinone /out/nebula /nebula
COPY --from=build-allinone --chown=65532:65532 /out/data /data
USER 65532:65532
ENV NEBULA_HOME=/data NEBULA_DB=/data/nebula.db NEBULA_ADDR=0.0.0.0:8210
VOLUME /data
EXPOSE 8210
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/nebula", "healthcheck"]
ENTRYPOINT ["/nebula"]
CMD ["serve"]

# The last stage is the default target: the vanilla core.
FROM ${DISTROLESS} AS core
COPY --from=build-core /out/nebula /nebula
COPY --from=build-core --chown=65532:65532 /out/data /data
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

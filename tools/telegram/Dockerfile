# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# The official Telegram bot is mikan's own code: cmd/mikan-telegram of the mikan release
# this tool's version names. Build from the repository root (CI passes VERSION from
# adapter.json; the image takes nothing from this repository):
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=0.5.1.0 \
#     -f tools/telegram/Dockerfile .
# Go cross-compiles on the build platform; only the final stage is the target's.
# The syntax line and the base images are pinned by digest next to their tag, so a rebuild
# takes the same bytes; dependabot (.github/dependabot.yml) proposes a new digest for the
# FROM lines when their tag moves (the syntax line is moved by hand).
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
# The mikan release to build, without the "v": the tool's version in adapter.json, so one
# version is always the same source.
ARG VERSION
RUN test -n "$VERSION" || { echo "VERSION (the mikan release) is required"; exit 1; }
WORKDIR /src
RUN git clone --depth 1 --branch "v${VERSION}" https://github.com/Miroshka000/mikan.git . && \
    git log -1 --format="mikan v${VERSION} at %H"
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# Filled in by BuildKit for each platform. A default here would win over it and put
# amd64 binaries into the arm64 image.
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/mikan-telegram ./cmd/mikan-telegram
# The binary must be the image's own architecture: the ELF machine field says so.
RUN case "$TARGETARCH" in amd64) want="3e 00" ;; arm64) want="b7 00" ;; *) want="" ;; esac; \
    got=$(od -A n -t x1 -j 18 -N 2 /out/mikan-telegram | tr -s " " | sed "s/^ //"); \
    if [ -n "$want" ] && [ "$got" != "$want" ]; then echo "the bot is not built for $TARGETARCH (ELF machine $got)"; exit 1; fi

# Static binary and CA certificates, no shell; runs as 65532 and writes no files (its state
# is in the panel's KV), so a read-only root file system is fine.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/mikan-telegram /mikan-telegram
USER 65532:65532
ENTRYPOINT ["/mikan-telegram"]

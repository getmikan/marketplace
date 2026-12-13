# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# Build from the repository root:
#   docker buildx build --platform linux/amd64,linux/arm64 -f payments/cryptobot/Dockerfile .
# Go cross-compiles on the build platform; only the final stage is the target's.
# The syntax line and the base images are pinned by digest next to their tag, so a rebuild
# takes the same bytes; dependabot (.github/dependabot.yml) proposes a new digest for the
# FROM lines when their tag moves (the syntax line is moved by hand).
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
WORKDIR /src
COPY go.mod ./
COPY internal/ internal/
COPY payments/cryptobot/ payments/cryptobot/
# Filled in by BuildKit for each platform. A default here would win over it and put
# amd64 binaries into the arm64 image.
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/adapter ./payments/cryptobot
# The binary must be the image's own architecture: the ELF machine field says so.
RUN case "$TARGETARCH" in amd64) want="3e 00" ;; arm64) want="b7 00" ;; *) want="" ;; esac; \
    got=$(od -A n -t x1 -j 18 -N 2 /out/adapter | tr -s " " | sed "s/^ //"); \
    if [ -n "$want" ] && [ "$got" != "$want" ]; then echo "the adapter is not built for $TARGETARCH (ELF machine $got)"; exit 1; fi

# Static binary and CA certificates, no shell; runs as 65532 and writes no files, so a
# read-only root file system is fine.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/adapter /adapter
USER 65532:65532
ENTRYPOINT ["/adapter"]

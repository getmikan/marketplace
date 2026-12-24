# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# The official Telegram bot of protocol v3 is mikan's own code: cmd/mikan-telegram at the commit
# source.json names. Build from addons/, of which the image takes source.json and the manifest:
#   docker buildx build --platform linux/amd64,linux/arm64 -f tools/telegram/Dockerfile .
# Go cross-compiles on the build platform; only the final stage is the target's.
# The syntax line and the base images are pinned by digest next to their tag, so a rebuild
# takes the same bytes; dependabot (.github/dependabot.yml) proposes a new digest for the
# FROM lines when their tag moves (the syntax line is moved by hand).
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4 AS build
COPY tools/telegram/source.json tools/telegram/mikan.addon.json /catalog/
WORKDIR /src
# GitHub gives out the commits of forks by their SHA too: that this one is of mikan's dev or main,
# and that its check telegrambot is green, catalog check asks before an image is built.
RUN commit="$(sed -n 's/.*"commit": *"\([0-9a-f]\{40\}\)".*/\1/p' /catalog/source.json)"; \
    if [ -z "$commit" ]; then echo "source.json names no commit"; exit 1; fi; \
    git init -q . && \
    git fetch -q --depth 1 https://github.com/Miroshka000/mikan.git "$commit" && \
    git -c advice.detachedHead=false checkout -q --detach FETCH_HEAD && \
    test "$(git rev-parse HEAD)" = "$commit"
# The bot was checked with the manifest that lies next to its code. The one the catalog signs may
# differ from it in the publisher's key alone.
RUN diff -u -I '^ *"publisher": {"ns": "getmikan", "key": "ed25519:[^"]*"},$' \
      /catalog/mikan.addon.json cmd/mikan-telegram/mikan.addon.json
# Filled in by BuildKit for each platform. A default here would win over it and put
# amd64 binaries into the arm64 image.
ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0
# The bot lives on the public addon API alone, as anybody's addon does.
RUN --mount=type=cache,target=/go/pkg/mod \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go list -deps ./cmd/mikan-telegram > /tmp/deps && \
    if grep -E '^mikan/internal/panel(/|$)' /tmp/deps; then echo "the bot links the panel"; exit 1; fi
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/mikan-telegram ./cmd/mikan-telegram
# The binary must be the image's own architecture: the ELF machine field says so.
RUN case "$TARGETARCH" in amd64) want="3e 00" ;; arm64) want="b7 00" ;; *) want="" ;; esac; \
    got=$(od -A n -t x1 -j 18 -N 2 /out/mikan-telegram | tr -s " " | sed "s/^ //"); \
    if [ -n "$want" ] && [ "$got" != "$want" ]; then echo "the bot is not built for $TARGETARCH (ELF machine $got)"; exit 1; fi

# A static binary and no shell; runs as 65532 and writes no files, so a read-only root file
# system is fine. Its only way out is the panel.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/mikan-telegram /mikan-telegram
USER 65532:65532
ENTRYPOINT ["/mikan-telegram"]

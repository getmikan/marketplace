# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# The fake payment providers of the stands (main.go). Not an addon: nothing publishes this image,
# a stand builds it, from addons/:
#   docker build -f cmd/fakeproviders/Dockerfile -t fakeproviders .
# The base images are those of the adapters (payments/Dockerfile), pinned the same way.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
# go.mod names a patch release of Go, and the image may be behind it.
ENV GOTOOLCHAIN=auto
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/fakeproviders/ cmd/fakeproviders/
# Filled in by BuildKit for the platform of the stand.
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/fakeproviders ./cmd/fakeproviders

# The certificate, its key and the CA of the stand are mounted, readable to 65532: none is in the
# image.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/fakeproviders /fakeproviders
USER 65532:65532
ENTRYPOINT ["/fakeproviders"]

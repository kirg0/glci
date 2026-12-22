# CI image for glci: a static binary on alpine with git (ADR-0243).
# scratch is not an option: env.git needs git on PATH.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/go-yaml/go.mod third_party/go-yaml/
RUN go mod download
ARG GLCI_VERSION
COPY . .
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/kirg0/glci/internal/app.stampedVersion=${GLCI_VERSION}" \
    -o /out/glci ./cmd/glci

# No ENTRYPOINT and no USER: the runner feeds `script:` to the image's shell,
# and git inside the job runs as the uid that checked the repository out.
FROM alpine:3.24
LABEL org.opencontainers.image.source="https://github.com/kirg0/glci" \
      org.opencontainers.image.licenses="Apache-2.0"
RUN apk add --no-cache git
COPY --from=build /out/glci /usr/local/bin/glci

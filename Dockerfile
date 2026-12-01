# CI image for glci: a static binary on alpine with git (ADR-0243).
# scratch is not an option: env.git needs git on PATH.
FROM golang:1.26.3-alpine AS build
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags='-s -w' -o /out/glci ./cmd/glci

# No ENTRYPOINT and no USER: the runner feeds `script:` to the image's shell,
# and git inside the job runs as the uid that checked the repository out.
FROM alpine:3.24
RUN apk add --no-cache git
COPY --from=build /out/glci /usr/local/bin/glci

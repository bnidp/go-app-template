# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#
# Multi-stage build, run by CI as `docker buildx build -f Containerfile .` for linux/amd64 and
# linux/arm64, each on its own kind of machine. Both base images are pinned by digest; Renovate moves tag
# and digest together. The Go version of the build stage must equal the one of mise.toml and go.mod
# (`mise run lint` checks it).

FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
# A layer of its own, kept until the dependencies change. go.sum has their checksums.
COPY go.mod go.sum ./
RUN go mod download
# Only what the build needs; add a COPY here (and to .dockerignore) for files embedded at build time.
COPY *.go ./
RUN --network=none --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /out/app .
# The licences of what is compiled in ask for their text to go with the binary.
RUN --network=none go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . | sort -u | \
    while read -r module dir; do \
      mkdir -p "/out/licenses/$module" && cp "$dir"/LICENSE* "/out/licenses/$module/" || exit 1; \
    done

# distroless: no shell, no package manager, no libc; CA certificates and time zones; user 65532.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/licenses /licenses
COPY --from=build /out/app /app
USER 65532:65532
ENTRYPOINT ["/app"]

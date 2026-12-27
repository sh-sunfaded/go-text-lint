# syntax=docker/dockerfile:1
#
# One image for both deployments: local (docker compose) and Cloud Run.

# --- build stage -----------------------------------------------------------
FROM golang:1.26-alpine AS build
WORKDIR /src

# Download modules first so that this layer is cached across code changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=0.1.0
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X main.Version=${VERSION}" \
      -o /out/go-text-lint ./server \
 && mkdir -p /out/dict /out/data

# --- runtime stage ---------------------------------------------------------
# distroless/static: no shell, no package manager, runs as a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/go-text-lint /go-text-lint
# Writable directory for USER_DICT_PATH; a named volume mounted here starts
# with this ownership.
COPY --from=build --chown=65532:65532 /out/dict /dict
COPY --from=build --chown=65532:65532 /out/data /data

ENV PORT=8080
EXPOSE 8080 8081
USER nonroot:nonroot
ENTRYPOINT ["/go-text-lint"]

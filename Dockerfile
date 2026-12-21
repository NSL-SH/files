# syntax=docker/dockerfile:1

# 1) Build the Svelte UI -> internal/ui/dist
# Node major matches web/package.json engines and dev/build.sh; the digest pins
# the exact image so two builds of one commit use the same toolchain.
FROM node:22-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070 AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build   # writes to /src/internal/ui/dist

# 2) Build the Go binary with the UI embedded
# The digest pins the exact toolchain image, as for node above.
FROM golang:1.26-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/ui/dist ./internal/ui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /files ./cmd/files

# 3) Minimal runtime.
#
# Deliberately smaller than maison's: no docker-cli, no bash, no hook shell. This
# app never shells out — it only reads and writes files — so the image is the
# binary plus two things it genuinely needs:
#   ca-certificates  nothing outbound today, but a bare image makes any future
#                    HTTPS call fail with an opaque x509 error
#   tzdata           TZ names the container's timezone (log timestamps); without
#                    the database every zone silently resolves to UTC
# The base digest and the package versions pin what ships, so two builds of one
# commit carry the same CA bundle and zone database. Versions are those of the
# alpine v3.25 main repository; bump them together with the digest.
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
RUN apk add --no-cache ca-certificates=20261020-r0 tzdata=2026f-r0
COPY --from=backend /files /files
EXPOSE 8080
ENTRYPOINT ["/files"]

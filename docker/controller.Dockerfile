FROM oven/bun:1.4.4 AS ui

ARG VERSION=development

WORKDIR /usr/src

COPY ui/package.json ui/bun.lock /usr/src/
RUN bun install --frozen-lockfile

COPY ui/index.html ui/vite.config.ts ui/tsconfig.json ui/env.d.ts /usr/src/
COPY ui/public /usr/src/public
COPY ui/src /usr/src/src

RUN VITE_APP_VERSION=${VERSION} bun run build


FROM alpine:3.23.3 AS restic

ARG TARGETARCH
ARG RESTIC_VERSION=0.18.1

# The controller shells out to restic (probe, init, check, snapshots, browse); the runtime image has
# no shell or package manager, so the binary is fetched and checked here.
RUN apk add --no-cache curl bzip2 && \
    cd /tmp && \
    curl -fLO "https://github.com/restic/restic/releases/download/v${RESTIC_VERSION}/restic_${RESTIC_VERSION}_linux_${TARGETARCH}.bz2" && \
    curl -fLO "https://github.com/restic/restic/releases/download/v${RESTIC_VERSION}/SHA256SUMS" && \
    grep " restic_${RESTIC_VERSION}_linux_${TARGETARCH}.bz2\$" SHA256SUMS | sha256sum -c - && \
    bunzip2 "restic_${RESTIC_VERSION}_linux_${TARGETARCH}.bz2" && \
    install -m 0755 "restic_${RESTIC_VERSION}_linux_${TARGETARCH}" /usr/local/bin/restic


FROM golang:1.26.11 AS build

ARG VERSION=development

WORKDIR /usr/src
COPY go.mod /usr/src/go.mod
COPY go.sum /usr/src/go.sum

RUN go mod download

COPY cmd /usr/src/cmd
COPY internal /usr/src/internal

COPY --from=ui /usr/src/dist /usr/src/internal/web/html

RUN CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=${VERSION}" -o /usr/app/controller ./cmd/controller


FROM gcr.io/distroless/static-debian12:nonroot

# restic's cache goes to /tmp (writable for any uid, also a chart's runAsUser); with
# readOnlyRootFilesystem mount an emptyDir at /tmp.
ENV RESTIC_CACHE_DIR=/tmp/restic

COPY --from=restic /usr/local/bin/restic /usr/local/bin/restic
COPY --from=build /usr/app/controller /usr/app/controller

USER nonroot:nonroot
ENTRYPOINT ["/usr/app/controller"]

# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder
ARG VERSION=dev
ARG REVISION=unknown
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

# Copy pre-generated templ files and pre-built static assets from CI
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags "-X main.version=${VERSION} -X main.revision=${REVISION}" -o /out/learnd ./cmd/learnd

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG LOG_LEVEL=info
ARG VERSION=dev
ARG REVISION=unknown
WORKDIR /app

RUN apk add --no-cache ca-certificates

COPY --from=builder /out/learnd ./learnd
COPY --from=builder /src/static ./static

RUN addgroup -S learnd \
    && adduser -S -G learnd learnd \
    && chown -R learnd:learnd /app

LABEL org.opencontainers.image.source="https://github.com/bitofbytes-io/learnd" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.title="learnd" \
      org.opencontainers.image.description="Learnd web application"

ENV PORT=4500
ENV LOG_LEVEL=${LOG_LEVEL}
USER learnd

# Liveness only. /ready also checks the database, so a blip must not fail this probe.
HEALTHCHECK --interval=30s --timeout=5s --start-period=90s --retries=3 CMD wget -q -Y off -O /dev/null http://127.0.0.1:${PORT}/health || exit 1

EXPOSE 4500
CMD ["./learnd"]

# Build stage
FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
RUN CGO_ENABLED=0 go build \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
    -o /outpost-publish ./cmd/outpost-publish

# Runtime stage
FROM alpine:3.21

RUN apk add --no-cache rsync openssh-client

RUN mkdir -p /out /keys /config
COPY --from=builder /outpost-publish /usr/local/bin/outpost-publish

WORKDIR /config
ENV OUTPOST_PUBLISH_CONFIG=/config/sites.yaml
ENV OUTPOST_PUBLISH_OUT_DIR=/out
ENV OUTPOST_PUBLISH_KEYS_DIR=/keys

ENTRYPOINT ["/usr/local/bin/outpost-publish"]
CMD ["--help"]

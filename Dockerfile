# syntax=docker/dockerfile:1

FROM golang:1.25-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/multi-chain-indexer ./cmd/indexer

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget \
    && addgroup -S indexer \
    && adduser -S -G indexer indexer

COPY --from=builder /out/multi-chain-indexer /usr/local/bin/multi-chain-indexer

USER indexer
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/multi-chain-indexer"]

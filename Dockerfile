# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY sdk/ ./sdk/

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/mudcast-server ./cmd/mudcast-server \
 && mkdir -p /data

FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder /out/mudcast-server /usr/local/bin/mudcast-server
COPY --from=builder --chown=nonroot:nonroot /data /data
COPY web/ /app/web/
COPY packages/ /app/packages/

VOLUME ["/data"]
EXPOSE 8787

ENTRYPOINT ["/usr/local/bin/mudcast-server"]
CMD ["-addr", "0.0.0.0:8787", "-data-dir", "/data", "-web-dir", "/app/web", "-packages-dir", "/app/packages"]

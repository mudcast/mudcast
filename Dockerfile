# syntax=docker/dockerfile:1
#
# MUDcast hub image. Stage 1 builds the static site (Svelte app, /docs/, packages) and the
# /downloads/ files with the Makefile; stage 2 builds the Go binary; the runtime is distroless
# (no shell, nonroot).
#
# Run it with the host reverse proxy on the same loopback (see deploy/README.md):
#   docker run -d --name mudcast --network host \
#     --env-file /etc/mudcast/mudcast.env \
#     -v mudcast-data:/data mudcast/mudcast:local
# Keep the session secret stable: changing it ends sessions and renames Google broadcasters.
#
# --network host keeps the proxy's source address at 127.0.0.1, which -trusted-proxy expects.
# MUDCAST_SESSION_SECRET is intentionally NOT set in the image: it must be supplied at run time.

# ---- Go toolchain, borrowed by stage 1 to cross-compile the downloadable CLI ----------------
FROM golang:1.26-bookworm AS gotool

# ---- Stage 1: static site and downloads (node + go + make) ---------------------------------
FROM node:26-bookworm AS site
COPY --from=gotool /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}" GOTOOLCHAIN=local
WORKDIR /src
# .dockerignore keeps secrets, local output and installed dependencies out of this context.
COPY . .
RUN go mod download
# `downloads` must follow `site`, which wipes dist/web.
RUN make site cli downloads verify-downloads

# ---- Stage 2: hub binary -------------------------------------------------------------------
FROM golang:1.26-bookworm AS server
WORKDIR /src
COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY sdk/ ./sdk/

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/mudcast-server ./cmd/mudcast-server \
 && mkdir -p /out/data

# ---- Stage 3: runtime ----------------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=server /out/mudcast-server /usr/local/bin/mudcast-server
COPY --from=server --chown=nonroot:nonroot /out/data /data
COPY --from=site /src/dist/web /app/web
COPY --from=site /src/dist/packages /app/packages

VOLUME ["/data"]
EXPOSE 8787

ENTRYPOINT ["/usr/local/bin/mudcast-server"]
CMD ["-addr", "127.0.0.1:8787", \
     "-data-dir", "/data", \
     "-web-dir", "/app/web", \
     "-packages-dir", "/app/packages", \
     "-production", \
     "-require-auth", \
     "-min-delay", "30", \
     "-mssp-interval", "0", \
     "-max-streams", "12", \
     "-public-url", "https://mudcast.org", \
     "-trusted-proxy", "127.0.0.1"]

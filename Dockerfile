# syntax=docker/dockerfile:1
# Builds the relay and the browser client (sim.wasm + TS bundle) into one
# small image. The relay serves the client, the WebSocket and the replays.

FROM golang:1.26-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/relay ./cmd/relay \
 && mkdir -p /out/client \
 && GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o /out/client/sim.wasm ./cmd/wasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" /out/client/ \
 && gzip -9 -k /out/client/sim.wasm

FROM node:22-bookworm-slim AS web
WORKDIR /src/client
COPY client/package.json client/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY client ./
RUN npm run build

FROM gcr.io/distroless/static-debian12
# Runs as root so it can write to the Fly volume, which is mounted
# root-owned. It needs no other privileges.
COPY --from=go /out/relay /app/relay
COPY --from=go /out/client /app/client
COPY --from=web /src/client/dist/app.js /src/client/dist/index.html /app/client/
ENV ADDR=0.0.0.0:8080 \
    STATIC_DIR=/app/client \
    REPLAY_DIR=/data/replays
EXPOSE 8080
ENTRYPOINT ["/app/relay"]

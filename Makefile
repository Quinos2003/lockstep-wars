GOROOT := $(shell go env GOROOT)
WASM_EXEC := $(firstword $(wildcard $(GOROOT)/lib/wasm/wasm_exec.js $(GOROOT)/misc/wasm/wasm_exec.js))

.PHONY: all test vet wasm client run clean smoke

all: test client

vet:
	go vet ./...
	GOOS=js GOARCH=wasm go vet ./cmd/wasm ./internal/adapters/inbound/wasmjs

test: vet
	go test -race ./...

wasm:
	mkdir -p client/dist
	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o client/dist/sim.wasm ./cmd/wasm
	cp "$(WASM_EXEC)" client/dist/wasm_exec.js

client: wasm
	cd client && npm install --no-audit --no-fund && npm run build

run:
	go run ./cmd/relay

# Two headless players (the real WASM build in Node) against a running relay.
smoke:
	node client/smoke/smoke.mjs

clean:
	rm -rf client/dist bin replays

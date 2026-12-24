GOROOT := $(shell go env GOROOT)
WASM_EXEC := $(firstword $(wildcard $(GOROOT)/lib/wasm/wasm_exec.js $(GOROOT)/misc/wasm/wasm_exec.js))

.PHONY: all test vet wasm client run clean smoke docker

all: test client

vet:
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; echo "gofmt needed"; exit 1)
	go vet ./...
	GOOS=js GOARCH=wasm go vet ./...

test: vet
	go test -race ./...

wasm:
	mkdir -p client/dist
	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o client/dist/sim.wasm ./cmd/wasm
	cp "$(WASM_EXEC)" client/dist/wasm_exec.js
	gzip -9 -k -f client/dist/sim.wasm
	@ls -l client/dist/sim.wasm client/dist/sim.wasm.gz | awk '{print $$5, $$9}'

client: wasm
	cd client && npm install --no-audit --no-fund && npm run build

run:
	go run ./cmd/relay

# Two headless players (the real WASM build in Node) against a running relay.
smoke:
	node client/smoke/smoke.mjs

docker:
	docker build -t lockstep-wars .

clean:
	rm -rf client/dist bin replays

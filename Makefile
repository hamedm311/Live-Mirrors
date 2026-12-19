GO      ?= $(shell command -v go || echo /usr/local/go/bin/go)
VERSION ?= $(shell date -u +%Y.%m.%d-%H%M)
BIN     := bin/livemirror

.PHONY: build test race vet install clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/livemirror

test:
	$(GO) test ./...

race:
	CGO_ENABLED=1 $(GO) test -race ./...

vet:
	$(GO) vet ./...

install: build
	sudo ./deploy/install.sh $(BIN)

clean:
	rm -rf bin

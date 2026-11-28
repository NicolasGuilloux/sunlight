# Sunlight build helpers. Requires Go >= 1.26.
GO       ?= go
BIN      ?= bin
PKG      := github.com/NicolasGuilloux/sunlight
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X $(PKG)/internal/version.Version=$(VERSION)
GOFLAGS  := -trimpath
IMAGE    ?= ghcr.io/nicolasguilloux/sunlight

export CGO_ENABLED = 0

.PHONY: all build linux windows cross test vet fmt check docker clean

all: check cross

build: ## Build for the host platform
	$(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/sunlight ./cmd/sunlight

linux: ## Build linux/amd64 and linux/arm64 static binaries
	GOOS=linux GOARCH=amd64 $(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/sunlight-linux-amd64 ./cmd/sunlight
	GOOS=linux GOARCH=arm64 $(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/sunlight-linux-arm64 ./cmd/sunlight

windows: ## Build windows/amd64
	GOOS=windows GOARCH=amd64 $(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/sunlight-windows-amd64.exe ./cmd/sunlight

cross: linux windows

test:
	$(GO) test ./...

vet: ## Vet for every target platform
	$(GO) vet ./...
	GOOS=linux $(GO) vet ./...
	GOOS=windows $(GO) vet ./...

fmt:
	gofmt -s -w .

check: vet test

docker:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) -t $(IMAGE):latest .

clean:
	rm -rf $(BIN)

GO ?= go
BIN := outpost-publish
GO_FILES := $(shell find . -name '*.go' -not -path './.git/*')

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: all build build-linux test fmt fmt-check vet check clean docker

all: build

build:
	CGO_ENABLED=0 $(GO) build -ldflags="$(LDFLAGS)" -o $(BIN) ./cmd/outpost-publish

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags="$(LDFLAGS)" -o $(BIN)-linux-amd64 ./cmd/outpost-publish

test:
	$(GO) test -v ./...

fmt:
	gofmt -w $(GO_FILES)

fmt-check:
	@files="$$(gofmt -l $(GO_FILES))"; \
	if [ -n "$$files" ]; then \
		echo "gofmt needed:"; \
		echo "$$files"; \
		exit 1; \
	fi

vet:
	$(GO) vet ./...

check: fmt-check vet test

docker:
	docker build -t outpost-publish:latest .

clean:
	rm -f $(BIN) $(BIN)-linux-amd64

GO ?= go
BINARY ?= bin/cobalt
PKG ?= ./...

.PHONY: build run test fmt vet clean

build:
	@mkdir -p $(dir $(BINARY))
	$(GO) build -o $(BINARY) ./cmd/cobalt

run: build
	./$(BINARY)

test:
	$(GO) test -race -v $(PKG)

fmt:
	$(GO) fmt $(PKG)

vet:
	$(GO) vet $(PKG)

clean:
	rm -rf bin/ cobalt

BIN     := bin/loadline
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint demo target check docker clean

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/loadline

test:
	go test -race ./...

lint:
	golangci-lint run ./...

demo: build
	$(BIN) serve -demo

target: build
	$(BIN) target

check: build
	$(BIN) check examples/*.json internal/demo/plans/*.json

docker:
	docker build --build-arg VERSION=$(VERSION) -t loadline:$(VERSION) .

clean:
	rm -rf bin dist loadline-runs

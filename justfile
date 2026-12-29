BINARY_NAME := "baton"
BINARY_PATH := "./" + BINARY_NAME
CMD_PATH := "./cmd/" + BINARY_NAME
INSTALL_DIR := env("HOME") + "/.local/bin"
VERSION := `git describe --tags --always --dirty 2>/dev/null || echo "dev"`
BUILD_FLAGS := "-ldflags \"-X main.version=" + VERSION + "\""

build:
    @go build {{BUILD_FLAGS}} -o {{BINARY_PATH}} {{CMD_PATH}}

# Renaming into place keeps a running baton on the version it started with.
install: build
    @mkdir -p {{INSTALL_DIR}}
    @cp {{BINARY_PATH}} {{INSTALL_DIR}}/.{{BINARY_NAME}}.new
    @mv {{INSTALL_DIR}}/.{{BINARY_NAME}}.new {{INSTALL_DIR}}/{{BINARY_NAME}}

test:
    @go test -race ./...

test-verbose:
    @go test -race -v ./...

fmt:
    @gofmt -w .

lint:
    @golangci-lint run ./...

check:
    test -z "$(gofmt -l .)"
    just lint
    just test

clean:
    @rm -f {{BINARY_PATH}}
    @go clean

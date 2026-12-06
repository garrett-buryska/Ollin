.PHONY: all build build-web build-go dev test test-go test-web clean

BINARY := bin/ollin

all: build

build-web:
	cd web && npm run build

build-go:
	go build -o $(BINARY) ./cmd/ollin

build: build-web build-go

test-go: build-web
	go test -p 1 ./...

test-web:
	cd web && npm test

test: test-go test-web

dev-web:
	cd web && npm run dev

dev-go:
	go run ./cmd/ollin

clean:
	rm -rf bin/ web/dist/*

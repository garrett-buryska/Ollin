.PHONY: all build build-web build-go dev test test-go test-web test-scripts clean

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

test-scripts:
	bash tests/host_scripts_test.sh

test: test-go test-web test-scripts

dev-web:
	cd web && npm run dev

dev-go:
	go run ./cmd/ollin

clean:
	rm -rf bin/ web/dist/*

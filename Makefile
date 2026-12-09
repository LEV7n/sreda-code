.PHONY: build test race check demo

build:
	go build -o bin/sreda ./cmd/sreda
	go build -o bin/sreda-module ./cmd/sreda-module

test:
	go test ./... -timeout 120s

race:
	go test -race ./... -timeout 120s

check:
	test -z "$$(gofmt -l cmd internal modules sdk tests)"
	go vet ./...

# Run from the repository root; profile executable paths are profile-relative.
demo: build
	./bin/sreda -profile profiles/minimal.json -script profiles/demo.cli

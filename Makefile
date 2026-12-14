.PHONY: build test vet lint fmt-check sast check

build:
	CGO_ENABLED=0 go build -o bin/tofuops ./cmd/tofuops

test:
	go test -race ./...

vet:
	go vet ./...

lint:
	./scripts/run-golangci-lint.sh ./...

fmt-check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

sast:
	TOFUOPS_SEMGREP_PACKS=1 ./scripts/run-semgrep.sh

check: fmt-check vet lint test

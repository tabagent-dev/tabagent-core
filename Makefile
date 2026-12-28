GO ?= go
GOLANGCI_LINT ?= golangci-lint
GOVULNCHECK ?= govulncheck
STRICT_LINT ?= $(if $(CI),1,0)

BUILD_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: test test-race lint check-arch check-hygiene build-matrix vuln check

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

lint:
	@if $(GOLANGCI_LINT) --version >/dev/null 2>&1; then \
		$(GOLANGCI_LINT) run ./...; \
	elif [ "$(STRICT_LINT)" = "1" ]; then \
		echo "golangci-lint is required when STRICT_LINT=1" >&2; \
		exit 1; \
	else \
		echo "golangci-lint is not runnable; running gofmt and go vet checks"; \
		unformatted=$$(gofmt -l .); \
		if [ -n "$$unformatted" ]; then echo "$$unformatted"; exit 1; fi; \
	fi
	$(GO) vet ./...
	@if gocyclo -over 9999 tools/checkarch/rules.go >/dev/null 2>&1; then \
		out=$$(gocyclo -over 15 $$(find . -name '*.go' -not -path './.git/*')); \
		if [ -n "$$out" ]; then echo "$$out"; exit 1; fi; \
	elif [ "$(STRICT_LINT)" = "1" ]; then \
		echo "gocyclo is required when STRICT_LINT=1" >&2; \
		exit 1; \
	else \
		echo "gocyclo is not runnable; skipping standalone complexity check"; \
	fi

check-arch:
	$(GO) run ./tools/checkarch

check-hygiene:
	$(GO) run ./tools/checkhygiene

build-matrix:
	@for target in $(BUILD_TARGETS); do \
		os=$${target%/*}; \
		arch=$${target#*/}; \
		echo "building $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch $(GO) build ./... || exit 1; \
	done

vuln:
	@if command -v $(GOVULNCHECK) >/dev/null 2>&1; then \
		$(GOVULNCHECK) ./...; \
	else \
		$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...; \
	fi

check: lint check-arch check-hygiene test-race build-matrix
	@echo "all checks passed"

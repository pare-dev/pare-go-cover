.PHONY: fmt vet lint test cover-branch dogfood check

GO ?= go
GO_TEST_FLAGS ?=
STATICCHECK ?= $(shell command -v staticcheck 2>/dev/null || echo "$$($(GO) env GOPATH)/bin/staticcheck")
GOPLS ?= $(shell command -v gopls 2>/dev/null || echo "$$($(GO) env GOPATH)/bin/gopls")
PARE_GO ?= $(GO) run github.com/pare-dev/pare-go/cmd/pare-go@v0.1.1
COVER_OUT ?= coverage.json

fmt:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	$(GO) vet ./...

lint:
	$(STATICCHECK) ./...
	@if [ -x "$(GOPLS)" ]; then \
		$(GOPLS) check $$(find . -name '*.go' -not -path './.git/*'); \
	fi

test:
	@out=$$($(GO) test $(GO_TEST_FLAGS) -v -cover ./...); \
	status=$$?; \
	echo "$$out"; \
	if [ $$status -ne 0 ]; then exit $$status; fi; \
	bad=$$(echo "$$out" | grep -E 'coverage: [0-9]+\.[0-9]+% of statements' | grep -v 'coverage: 100\.0% of statements' || true); \
	if [ -n "$$bad" ]; then \
		echo "Coverage below 100.0%:"; \
		echo "$$bad"; \
		exit 1; \
	fi

cover-branch:
	$(GO) run ./cmd/pare-go-cover -o $(COVER_OUT) ./...
	$(PARE_GO) check --coverage-only --show-missing --coverage ./$(COVER_OUT) --line-floor 100 --branch-floor 100 --format text

dogfood:
	$(PARE_GO) check --fail-on-warn --format text

check: fmt vet lint test cover-branch dogfood

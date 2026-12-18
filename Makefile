.PHONY: fmt vet lint test cover-branch check

GO ?= go
STATICCHECK ?= $(shell command -v staticcheck 2>/dev/null || echo "$$($(GO) env GOPATH)/bin/staticcheck")
DOGFOOD_OUT ?= /tmp/pare-go-cover-dogfood.json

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

test:
	@out=$$($(GO) test -v -cover ./...); \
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
	$(GO) run ./cmd/pare-go-cover -o $(DOGFOOD_OUT) ./...
	@if grep -E '"missing_(lines|branches)": \[[^]]' $(DOGFOOD_OUT); then \
		echo "Missing lines or branches found in $(DOGFOOD_OUT)"; \
		exit 1; \
	fi
	@if ! grep -q '"missing_lines": \[\]' $(DOGFOOD_OUT) || ! grep -q '"missing_branches": \[\]' $(DOGFOOD_OUT); then \
		echo "Unexpected coverage report format in $(DOGFOOD_OUT)"; \
		exit 1; \
	fi

check: fmt vet lint test cover-branch

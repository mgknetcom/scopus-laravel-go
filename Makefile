# Every check runs in Docker, so Go does not need to be installed locally.
GO_IMAGE ?= golang:1.27
DOCKER   ?= docker
RUN       = $(DOCKER) run --rm -v "$(CURDIR)":/src -w /src \
            -v scopus-laravel-go-mod:/go/pkg/mod \
            -v scopus-laravel-go-build:/root/.cache/go-build \
            -e GOFLAGS=-buildvcs=false $(GO_IMAGE)

STATICCHECK = honnef.co/go/tools/cmd/staticcheck@latest
GOVULNCHECK = golang.org/x/vuln/cmd/govulncheck@latest

.PHONY: check fmt fmt-check tidy-check vet lint test vuln dash-check

## check: everything the pre-push hook and the release workflow run
check: fmt-check tidy-check vet lint test vuln dash-check

fmt:
	$(RUN) gofmt -w .

fmt-check:
	@out="$$($(RUN) gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

tidy-check:
	$(RUN) go mod tidy -diff

vet:
	$(RUN) go vet ./...

lint:
	$(RUN) go run $(STATICCHECK) ./...

test:
	$(RUN) go test -race -count=1 ./...

vuln:
	$(RUN) go run $(GOVULNCHECK) ./...

## dash-check: the long dash (U+2014) is not allowed anywhere in the repository
dash-check:
	@if git grep -n "$$(printf '\342\200\224')" -- . ; then echo "Long dash found, use a hyphen."; exit 1; fi

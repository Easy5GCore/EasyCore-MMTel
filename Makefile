# The tag and commit go into the binary; -version prints them with the
# configuration schema it reads.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

.PHONY: build test check fuzz

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/easyims-mmtel ./cmd/easyims-mmtel

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...

fuzz:
	@for t in simservs:FuzzCheck simservs:FuzzCompile simservs:FuzzParseDateTime xcap:FuzzParseRef xcap:FuzzParseSelector xcap:FuzzParse; do \
		go test ./$${t%%:*} -run '^$$' -fuzz "^$${t##*:}$$" -fuzztime 30s || exit 1; \
	done

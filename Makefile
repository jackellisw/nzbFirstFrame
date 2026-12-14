VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/jackellisw/nzbfirstframe/internal/version.Version=$(VERSION)

.PHONY: build test vet fmt clean screenshots

build:
	go build -ldflags "$(LDFLAGS)" -o bin/nzbff ./cmd/nzbff

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

clean:
	rm -rf bin

# README screenshots, rendered from the sample report. Needs freeze and chromium.
screenshots: build
	mkdir -p docs
	script -qc "stty cols 88; bin/nzbff report internal/render/testdata/sample.json" /dev/null \
		| sed -n '/dune-part-two/,/jellyfin +/p' > docs/terminal.ansi
	freeze docs/terminal.ansi --language ansi --window --padding 24 --output docs/terminal.png < /dev/null
	rm docs/terminal.ansi
	bin/nzbff report internal/render/testdata/sample.json -format html -o docs/report.html
	chromium --headless --disable-gpu --hide-scrollbars --window-size=1280,1650 \
		--screenshot=$(CURDIR)/docs/report.png file://$(CURDIR)/docs/report.html
	rm docs/report.html

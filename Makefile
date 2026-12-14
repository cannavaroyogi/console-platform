GO      ?= go
export GOTOOLCHAIN ?= local
VERSION ?= $(shell date +%Y%m%d%H%M%S)

.PHONY: all web build test image-local clean

all: build

web:            ## build the Next.js static export and copy it for go:embed
	cd web && npm ci --no-audit --no-fund && NEXT_TELEMETRY_DISABLED=1 npm run build
	rm -rf internal/webui/dist && mkdir -p internal/webui/dist && cp -r web/out/. internal/webui/dist/ && touch internal/webui/dist/.gitkeep

build: web      ## build bin/devconsole (static, UI embedded)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o bin/devconsole ./cmd/devconsole

test:
	$(GO) vet ./... && $(GO) test ./...

image-local: build  ## build + push the image inside k3s with kaniko (this VM)
	TAG=$(VERSION) ./deploy/vm-local/build-image.sh

clean:
	rm -rf bin web/out web/.next

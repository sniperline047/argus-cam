export CGO_ENABLED := 0

.PHONY: build test web-test vet vet-phone fmt-check phone-build door door-phone run-local check

build:
	go build -o bin/argus ./cmd/argus

test:
	go test -count=1 ./...

web-test:
	node --test tests/web/

vet:
	go vet ./...

vet-phone:
	GOOS=linux GOARCH=arm64 go vet ./...

fmt-check:
	@test -z "$$(gofmt -l .)" || { echo "not formatted:"; gofmt -l .; exit 1; }

phone-build:
	GOOS=linux GOARCH=arm64 go build -tags timetzdata -o /dev/null ./cmd/argus

door:
	go build -o bin/argus-door ./cmd/argus-door

door-phone:
	GOOS=linux GOARCH=arm64 go build -tags timetzdata -o /dev/null ./cmd/argus-door

run-local: build
	@grep -q '^PTZ_ENABLED=false' .env.local || { echo "refusing to start: .env.local must say PTZ_ENABLED=false so the test server never moves a camera"; exit 1; }
	./bin/argus -env .env.local

check: fmt-check vet vet-phone test web-test build phone-build door door-phone

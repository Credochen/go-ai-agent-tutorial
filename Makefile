.PHONY: fmt test race vet check eval-production

fmt:
	go fmt ./...

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

check: test race vet
	go mod verify
	test -z "$$(gofmt -l .)"
	go test -count=1 ./stages/07-production
	go run ./cmd/s07-production -eval
	go test -tags=integration ./test/integration/...

eval-production:
	go run ./cmd/s07-production -eval

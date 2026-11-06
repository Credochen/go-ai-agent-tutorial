.PHONY: fmt test race vet check

fmt:
	go fmt ./...

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

check: test race vet

.PHONY: fmt test race vet check eval-production web-install web-build docker-build compose-up compose-down compose-logs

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

web-install:
	npm --prefix web install --no-fund --no-audit

web-build: web-install
	npm --prefix web run build

# 交叉编译 linux/amd64 二进制并打包统一工作台镜像（含前端静态资源）。
docker-build: web-build
	mkdir -p deploy/build/bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o deploy/build/bin/workbench-api ./cmd/workbench-api
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o deploy/build/bin/workbench-worker ./cmd/workbench-worker
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o deploy/build/bin/workbench-migrate ./cmd/workbench-migrate
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o deploy/build/bin/workbench-web ./cmd/workbench-web
	docker build -f deploy/build/Dockerfile -t go-ai-agent/workbench:latest .

compose-up: docker-build
	docker compose -f deploy/compose/docker-compose.yaml up -d

compose-down:
	docker compose -f deploy/compose/docker-compose.yaml down

compose-logs:
	docker compose -f deploy/compose/docker-compose.yaml logs -f api worker migrate

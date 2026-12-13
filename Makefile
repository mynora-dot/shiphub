.PHONY: build run test vet check compose backup

build:
	go build ./cmd/shiphub

run:
	go run ./cmd/shiphub

test:
	go test -race ./...

vet:
	go vet ./...

check: vet test build

compose:
	docker compose --env-file configs/.env -f deploy/docker-compose.yml --profile backup up -d --build

backup:
	go run ./cmd/shiphub backup

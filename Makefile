.PHONY: build run test vet tidy docker-up docker-down

build:
	mkdir -p bin
	go build -o ./bin/multi-chain-indexer ./cmd/indexer

run: build
	./bin/multi-chain-indexer

test:
	go test -count=1 -race -cover ./...

vet:
	go vet ./...

tidy:
	go mod tidy

docker-up:
	docker compose up --build -d

docker-down:
	docker compose down

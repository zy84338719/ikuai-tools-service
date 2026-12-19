.PHONY: build run test race clean docker-build

BIN := bin/ikuai-tools-service

build:
	GOWORK=off go build -o $(BIN) ./cmd/server

run:
	GOWORK=off go run ./cmd/server -config configs/config.yaml

test:
	GOWORK=off go test -v ./...

race:
	GOWORK=off go test -race ./...

clean:
	rm -rf bin/

# Run from parent workspace containing ikuai-tools-service, ikuai-agent, ikuai-frontend
docker-build:
	cd .. && docker build -f ikuai-tools-service/Dockerfile -t ikuai-tools-service:latest .

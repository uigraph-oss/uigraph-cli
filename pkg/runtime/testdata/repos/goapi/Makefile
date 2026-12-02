TEST_POSTGRES_URL ?= postgres://app:secret@localhost:5432/app?sslmode=disable

.PHONY: build lint test-unit test-integration

build:
	go build ./...

lint:
	go vet ./...

test-unit:
	go test ./... -count=1

test-integration:
	TEST_POSTGRES_URL=$(TEST_POSTGRES_URL) go test ./tests/... -count=1

BIN := vpnelka

build:
	go build -o $(BIN) ./cmd/vpnelka

run: build
	./$(BIN)

test:
	go test ./...

tidy:
	go mod tidy

clean:
	rm -f $(BIN)

.PHONY: build run test tidy clean

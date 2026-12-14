BIN := vpnelka

build:
	go build -o $(BIN) ./cmd/vpnelka

install: build
	sudo ./install.sh

run: build
	./$(BIN)

test:
	go test ./...

tidy:
	go mod tidy

clean:
	rm -f $(BIN)

.PHONY: build install run test tidy clean

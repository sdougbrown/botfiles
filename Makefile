BINARY := botfiles
PKG := ./cmd/botfiles

.PHONY: verify fmtcheck fmt vet test build clean crosscheck

verify: fmtcheck vet test build

fmtcheck:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test -race -count=1 ./...

build:
	go build -o $(BINARY) $(PKG)

crosscheck:
	GOOS=darwin GOARCH=arm64 go vet ./...
	GOOS=darwin GOARCH=arm64 go build ./...

clean:
	rm -f $(BINARY)

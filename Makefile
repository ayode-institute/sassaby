.PHONY: build test test-fuse check install
build:
	go build -trimpath -o bin/sassaby ./cmd/sassaby
	go build -trimpath -o bin/sassaby-migrate ./cmd/sassaby-migrate
test:
	go test -race ./...
test-fuse:
	SASSABY_FUSE_TEST=1 go test -race ./... -count=1
check:
	bash tests/check_headers.sh
	go vet ./...
	bash -n install.sh
	bash tests/install_test.sh
install:
	./install.sh

# The engine's name lives in core/app/app.go; everything here reads it.
NAME    := $(shell sed -n 's/^const Name = "\(.*\)"/\1/p' core/app/app.go)
MODULE  := $(shell sed -n 's/^module //p' go.mod)
# Release builds take the version from a v1.2.3 tag; otherwise the default in
# core/app/app.go stands.
VERSION ?= $(shell git describe --tags --match 'v[0-9]*' 2>/dev/null | sed 's/^v//')
GO      ?= go
PREFIX  ?= /usr/local
BINDIR  ?= $(PREFIX)/bin
LDFLAGS := -s -w $(if $(VERSION),-X $(MODULE)/core/app.Version=$(VERSION))

.PHONY: build test check fmt install uninstall clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(NAME) ./cmd/engine

test:
	$(GO) test ./...

check:
	@test -z "$$(gofmt -l .)" || (gofmt -l .; echo "run make fmt"; exit 1)
	$(GO) vet ./...
	$(GO) test ./...

fmt:
	gofmt -w .

# install puts the binary in $(BINDIR), makes a $(NAME) system user, an env
# file in /etc/$(NAME) and a systemd unit, then initializes the data folder.
# Run it as root on a systemd host: sudo make install
install: build
	install -m 0755 bin/$(NAME) $(BINDIR)/$(NAME)
	id -u $(NAME) >/dev/null 2>&1 || useradd --system --home-dir /var/lib/$(NAME) --shell /usr/sbin/nologin $(NAME)
	install -d -m 0750 -o $(NAME) -g $(NAME) /var/lib/$(NAME)
	install -d -m 0750 -o root -g $(NAME) /etc/$(NAME)
	test -f /etc/$(NAME)/$(NAME).env || install -m 0640 -o root -g $(NAME) examples/env /etc/$(NAME)/$(NAME).env
	$(BINDIR)/$(NAME) unit > /etc/systemd/system/$(NAME).service
	runuser -u $(NAME) -- $(BINDIR)/$(NAME) init --data /var/lib/$(NAME)
	systemctl daemon-reload
	systemctl enable --now $(NAME)
	@echo "$(NAME) is running. Edit /etc/$(NAME)/$(NAME).env to change the address, then: systemctl restart $(NAME)"

uninstall:
	-systemctl disable --now $(NAME)
	rm -f /etc/systemd/system/$(NAME).service $(BINDIR)/$(NAME)
	systemctl daemon-reload
	@echo "Left /var/lib/$(NAME) (your ledger and backups) and /etc/$(NAME) in place."

clean:
	rm -f bin/$(NAME)

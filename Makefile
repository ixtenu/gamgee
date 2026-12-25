# Builds gamgee, and installs it with its man page, desktop entry, and icon.
#
#	make					build ./gamgee
#	make install				under /usr/local
#	make install PREFIX=$HOME/.local	for one user
#	make install PREFIX=/usr DESTDIR=dir	into dir, as a package is made
#	make uninstall				with the PREFIX it was installed with
#
# See README.md for build dependencies, which shell.nix provides.  The install
# target builds nothing if ./gamgee is newer than its sources, so running
# `sudo make install` after `make` does not run Go as root.

PREFIX = /usr/local
BINDIR = $(PREFIX)/bin
DATADIR = $(PREFIX)/share
MANDIR = $(DATADIR)/man
GO = go

ICONDIR = $(DATADIR)/icons/hicolor
PNGS = $(wildcard internal/desktop/gamgee-*.png)
SRC = go.mod go.sum $(shell find cmd internal -name '*.go') $(PNGS)

# For each PNG, n is its size, as in its name, gamgee-n.png.
EACHPNG = for f in $(PNGS); do n=$${f\#\#*-}; n=$${n%.png};

# Updates the desktop-entry and icon caches if they exist and the cache tools
# are available.  Packagers set DESTDIR and leave cache updates to the target
# system.
CACHES = if [ -z "$(DESTDIR)" ]; then \
		if command -v update-desktop-database >/dev/null; then \
			update-desktop-database -q "$(DATADIR)/applications"; fi; \
		if [ -f "$(ICONDIR)/icon-theme.cache" ] && command -v gtk-update-icon-cache >/dev/null; then \
			gtk-update-icon-cache -q -t -f "$(ICONDIR)"; fi; \
	fi

all: gamgee

gamgee: $(SRC)
	$(GO) build -o $@ ./cmd/gamgee

gamgee.exe: $(SRC)
	GOOS=windows CGO_ENABLED=0 $(GO) build -o $@ ./cmd/gamgee

gamgeew.exe: $(SRC)
	GOOS=windows CGO_ENABLED=0 $(GO) build -ldflags="-H=windowsgui" -o $@ ./cmd/gamgee

# The desktop entry starts the program by its full path, since the desktop's
# PATH may not have BINDIR in it.
install: gamgee
	install -d "$(DESTDIR)$(BINDIR)" "$(DESTDIR)$(MANDIR)/man1" "$(DESTDIR)$(DATADIR)/applications" "$(DESTDIR)$(ICONDIR)/scalable/apps"
	install -m 755 gamgee "$(DESTDIR)$(BINDIR)/gamgee"
	install -m 644 doc/gamgee.1 "$(DESTDIR)$(MANDIR)/man1/gamgee.1"
	sed -e 's|^Exec=gamgee|Exec=$(BINDIR)/gamgee|' -e 's|^TryExec=gamgee|TryExec=$(BINDIR)/gamgee|' \
		internal/desktop/gamgee.desktop >"$(DESTDIR)$(DATADIR)/applications/gamgee.desktop"
	chmod 644 "$(DESTDIR)$(DATADIR)/applications/gamgee.desktop"
	install -m 644 internal/desktop/gamgee.svg "$(DESTDIR)$(ICONDIR)/scalable/apps/gamgee.svg"
	$(EACHPNG) \
		install -d "$(DESTDIR)$(ICONDIR)/$${n}x$${n}/apps" && \
		install -m 644 $$f "$(DESTDIR)$(ICONDIR)/$${n}x$${n}/apps/gamgee.png" || exit 1; \
	done
	@$(CACHES)

uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/gamgee" "$(DESTDIR)$(MANDIR)/man1/gamgee.1" \
		"$(DESTDIR)$(DATADIR)/applications/gamgee.desktop" \
		"$(DESTDIR)$(ICONDIR)/scalable/apps/gamgee.svg"
	$(EACHPNG) rm -f "$(DESTDIR)$(ICONDIR)/$${n}x$${n}/apps/gamgee.png"; done
	@$(CACHES)

.PHONY: all install uninstall

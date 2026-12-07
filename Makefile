# SPDX-FileCopyrightText: 2026 Philip Eklöf
#
# SPDX-License-Identifier: MIT

BUILD_DIR := build
BINARY := $(BUILD_DIR)/binate
# agitate is binate implying --git, as a symlink to it.
GIT_LINK := $(BUILD_DIR)/agitate
# imaginate is binate taking archives without their formats, as a symlink
# to it.
ARCHIVES_LINK := $(BUILD_DIR)/imaginate
# spectate is a symlink to binate. It shows a single input on its own,
# accepting the same inputs as imaginate.
SINGLE_LINK := $(BUILD_DIR)/spectate
MANPAGES := $(BUILD_DIR)/man/binate.1 $(BUILD_DIR)/man/binate-manual.7
# The man pages of agitate, imaginate and spectate are symlinks to
# binate's.
GIT_MANPAGES := $(BUILD_DIR)/man/agitate.1 $(BUILD_DIR)/man/agitate-manual.7
ARCHIVES_MANPAGES := $(BUILD_DIR)/man/imaginate.1 $(BUILD_DIR)/man/imaginate-manual.7
SINGLE_MANPAGES := $(BUILD_DIR)/man/spectate.1 $(BUILD_DIR)/man/spectate-manual.7
# A man page's date: MAN_DATE if set, or its source's last commit date.
man_date = $(or $(MAN_DATE),$(shell git log -1 --format=%cs -- $(1) 2>/dev/null))
GOAMD64 ?= v3
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)
MD2MAN ?= go-md2man
TAGS ?=
GOTAGS := $(if $(TAGS),-tags $(TAGS))

.PHONY: all build man test fuzz vet screenshots clean

all: build

# Pass the version through the environment, so the shell does not parse it.
build: export BINATE_VERSION = $(VERSION)
build:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 GOAMD64=$(GOAMD64) go build $(GOTAGS) -trimpath -ldflags="-s -w -X main.version=$$BINATE_VERSION" -o $(BINARY) .
	ln -sfn $(notdir $(BINARY)) $(GIT_LINK)
	ln -sfn $(notdir $(BINARY)) $(ARCHIVES_LINK)
	ln -sfn $(notdir $(BINARY)) $(SINGLE_LINK)

man: $(MANPAGES) $(GIT_MANPAGES) $(ARCHIVES_MANPAGES) $(SINGLE_MANPAGES)

MAN_SCRIPTS := doc/scripts/md2man.sed doc/scripts/man.sed Makefile

# man_page renders Markdown $(1) as man page $(2) of section $(3), with
# volume title $(4), and post-processes it with sed scripts $(5) besides
# doc/scripts/man.sed, which keeps options typeable in UTF-8 output.
# doc/scripts/md2man.sed turns the Markdown's title and summary into the
# page's NAME. Links within a page leave their section's name, without the
# anchor go-md2man puts on the next line.
define man_page
	mkdir -p $(@D)
	{ printf '%s\n==\n\n# NAME\n\n%s - ' '$(2) $(3) "$(call man_date,$(1))" binate "$(4)"' '$(2)'; \
		sed -E -f doc/scripts/md2man.sed $(1); } > $@.md
	$(MD2MAN) -in $@.md -out $@
	rm $@.md
	sed -E -i -e '$$!N' -e 's/\n\\\[la\]#([^\\]|\\[^[])*\\\[ra\]//' -e 'P' -e 'D' $@
	sed -E -i -f doc/scripts/man.sed $(addprefix -f ,$(5)) $@
endef

$(BUILD_DIR)/man/binate.1: doc/binate.1.md doc/scripts/keys.sed $(MAN_SCRIPTS)
	$(call man_page,$<,binate,1,User Commands,doc/scripts/keys.sed)

$(GIT_MANPAGES): $(BUILD_DIR)/man/agitate%: $(BUILD_DIR)/man/binate%
	ln -sfn $(<F) $@

$(ARCHIVES_MANPAGES): $(BUILD_DIR)/man/imaginate%: $(BUILD_DIR)/man/binate%
	ln -sfn $(<F) $@

$(SINGLE_MANPAGES): $(BUILD_DIR)/man/spectate%: $(BUILD_DIR)/man/binate%
	ln -sfn $(<F) $@

$(BUILD_DIR)/man/binate-manual.7: doc/manual.md $(MAN_SCRIPTS)
	$(call man_page,$<,binate-manual,7,Miscellaneous Information Manual)

test:
	CGO_ENABLED=0 go test -count=1 $(GOTAGS) ./...

FUZZTIME ?= 10s
# Of each input that expands coverage, during which a worker reports nothing,
# so that of few workers, fuzzing mostly stalls at the default of 60s.
FUZZMINIMIZETIME ?= 5s
# Each fuzz test as package:name, as go test fuzzes one at a time.
FUZZ_TESTS := \
	display:FuzzContent display:FuzzContentPartial display:FuzzName display:FuzzStderr display:FuzzShellQuote \
	term:FuzzParseKey diff:FuzzLines diff:FuzzInline \
	git:FuzzParseTree git:FuzzLooseHeader git:FuzzApplyDelta git:FuzzParseEntry git:FuzzIndex \
	git:FuzzParseConfig git:FuzzResolve git:FuzzCommitGraph \
	formats/cpio:FuzzRead \
	formats/disk:FuzzRead \
	formats/erofs:FuzzRead \
	formats/fat:FuzzRead \
	formats/iso:FuzzRead \
	formats/tar:FuzzRead \
	formats/uki:FuzzRead \
	formats/zip:FuzzRead
# All are run, failing at the end if any failed.
fuzz:
	failed=; for t in $(FUZZ_TESTS); do \
		go test $(GOTAGS) ./internal/$${t%%:*} -run '^$$' -fuzz "^$${t#*:}\$$" -fuzztime=$(FUZZTIME) -fuzzminimizetime=$(FUZZMINIMIZETIME) -parallel=2 || failed="$$failed $$t"; \
	done; \
	if [ -n "$$failed" ]; then echo "failed:$$failed"; exit 1; fi

vet:
	go vet $(GOTAGS) ./...

# The screenshots in doc/screenshots, including a comparison of two tags
# in the Linux clone LINUX.
screenshots:
	@test -n "$(LINUX)" || { echo 'error: set LINUX to a clone of Linux' >&2; exit 1; }
	$(MAKE) build
	go -C doc/screenshots/gen run . -binate $(abspath $(BINARY)) -linux $(abspath $(LINUX)) -out $(abspath doc/screenshots)

clean:
	rm -rf $(BUILD_DIR)

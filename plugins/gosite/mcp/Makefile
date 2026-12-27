PLUGIN_ID   := gosite/mcp
PLUGIN_NAME := gosite-mcp
MAIN_PKG    := .

include ../../_templates/_shared/Makefile.inc

.PHONY: build

build: _build-bin _pack-zip
	@sha256sum $(OUT)/$(PLUGIN_NAME).zip | awk '{print "sha256:", $$1}'

# ====================================================================================
# Setup Project

include ../../../build/makelib/common.mk

# ====================================================================================
#  Options

include ../../../build/makelib/imagelight.mk

# ====================================================================================
# Targets

# The build context is this make's own temporary directory: the sub-make reuses
# it instead of creating another, and img.done removes it whether or not the
# build succeeds. The loaded image stays in Docker for xpkg packaging.
img.build:
	@$(INFO) docker build $(IMAGE)
	@$(MAKE) BUILD_ARGS="$(BUILD_ARGS) --load" IMAGE_TEMP_DIR="$(IMAGE_TEMP_DIR)" img.build.shared; \
		status=$$?; \
		$(MAKE) IMAGE_TEMP_DIR="$(IMAGE_TEMP_DIR)" img.done; \
		[ $$status -eq 0 ] || $(FAIL)
	@$(OK) docker build $(IMAGE)

img.publish:
	@$(INFO) Skipping image publish for $(IMAGE)
	@echo Publish is deferred to xpkg machinery
	@$(OK) Image publish skipped for $(IMAGE)

img.build.shared:
	@cp Dockerfile $(IMAGE_TEMP_DIR) || $(FAIL)
	@cp -r $(OUTPUT_DIR)/bin/ $(IMAGE_TEMP_DIR)/bin || $(FAIL)
	@# Collect the notices of every module in the provider. The tool runs on this machine, so it is built for it.
	@env -u GOOS -u GOARCH GOBIN=$(IMAGE_TEMP_DIR)/tools go install github.com/google/go-licenses/v2@v2.0.1 || $(FAIL)
	@cd $(ROOT_DIR) && GOROOT="$$(go env GOROOT)" GOOS=linux CGO_ENABLED=0 $(IMAGE_TEMP_DIR)/tools/go-licenses save ./cmd/provider \
		--ignore github.com/devantler-tech --save_path $(IMAGE_TEMP_DIR)/licenses || $(FAIL)
	@cp $(ROOT_DIR)/LICENSE $(IMAGE_TEMP_DIR)/licenses/LICENSE || $(FAIL)
	@goroot="$$(go env GOROOT)"; cp "$$goroot/LICENSE" $(IMAGE_TEMP_DIR)/licenses/GO-LICENSE 2>/dev/null || \
		cp "$$goroot/../LICENSE" $(IMAGE_TEMP_DIR)/licenses/GO-LICENSE || $(FAIL)
	@# Fail the build when a module in the provider has no notice.
	@for binary in $(IMAGE_TEMP_DIR)/bin/linux_*/provider; do \
		modules="$$(go version -m "$$binary" | awk '$$1 == "dep" && $$2 !~ /^github.com\/devantler-tech\// {print $$2}')"; \
		[ -n "$$modules" ] || { echo "cannot read the modules in $$binary"; exit 1; }; \
		for module in $$modules; do \
			[ -n "$$(find "$(IMAGE_TEMP_DIR)/licenses/$$module" -type f 2>/dev/null)" ] || \
				{ echo "no license notice for $$module"; exit 1; }; \
		done; \
	done || $(FAIL)
	@docker buildx build $(BUILD_ARGS) \
		--platform $(IMAGE_PLATFORMS) \
		-t $(IMAGE) \
		$(IMAGE_TEMP_DIR) || $(FAIL)

img.promote:
	@$(INFO) Skipping image promotion from $(FROM_IMAGE) to $(TO_IMAGE)
	@echo Promote is deferred to xpkg machinery
	@$(OK) Image promotion skipped for $(FROM_IMAGE) to $(TO_IMAGE)

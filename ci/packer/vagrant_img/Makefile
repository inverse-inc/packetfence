include ../../../config.mk
#==============================================================================
# Specific variables
#==============================================================================
### All these variables can be overriden by environment when calling with:
# VAR=value make -e target
# following values can be considered as default values
RESULT_DIR=results
DEV_GROUP=dev
STABLE_GROUP=stable
ANSIBLE_FORCE_COLOR=1
BOX_DESC='local-test'
# should follow semver X.Y.Z (to validate vagrant-cloud checks) and
# be unique at each build (see https://github.com/hashicorp/packer/issues/9492)
# generate: X.Y.UTC_DATE
# $$1 is to avoid make interpretation
BOX_VERSION=$(shell echo $(PF_MINOR_RELEASE) | echo "`cat -`.`date -u +%Y%m%d%H%M%S`")
# Cache selection also applies to direct make invocations outside Docker.
GALAXY_REQUIREMENTS = $(if $(filter node_box.%,$(BUILD_NAME)),../../../addons/vagrant/requirements.yml,provisioners/requirements.yml)
PACKER_WITH_ANSIBLE = bash ../../lib/ansible-galaxy-cache.sh "$(GALAXY_REQUIREMENTS)" "$(CURDIR)/ansible.cfg" packer
PACKER_LOG=1
# work only when PACKER_LOG value is different than 0
PACKER_LOG_PATH=/var/tmp/packer_$(shell date +%Y-%m_%d-%Hh%Mm%S.log)
# debian/trixie64 base box — downloaded once, QCOW2 extracted for packer disk_image build
# Keep DEBIAN_BASE_BOX_VERSION in sync with box_version in
# addons/vagrant/inventory/hosts, which pins the same box for the pristine VMs.
DEBIAN_BASE_BOX_VERSION ?= 13.20260519.1
DEBIAN_BASE_BOX_URL ?= https://vagrantcloud.com/debian/boxes/trixie64/versions/$(DEBIAN_BASE_BOX_VERSION)/providers/libvirt/amd64/vagrant.box
DEBIAN_BASE_BOX_CACHE_DIR ?= /tmp/packer-iso
DEBIAN_BASE_BOX_FILE := $(DEBIAN_BASE_BOX_CACHE_DIR)/trixie64.img
# Vagrant insecure key — downloaded from the official Vagrant repository
VAGRANT_INSECURE_KEY_URL ?= https://raw.githubusercontent.com/hashicorp/vagrant/main/keys/vagrant
VAGRANT_INSECURE_KEY_DIR := $(CURDIR)/provisioners/keys
VAGRANT_INSECURE_KEY_FILE := $(VAGRANT_INSECURE_KEY_DIR)/vagrant_insecure_key
#==============================================================================
# Targets
#==============================================================================
.PHONY: download-vagrant-key
download-vagrant-key:
	@if [ ! -f "$(VAGRANT_INSECURE_KEY_FILE)" ]; then \
		echo "===> Downloading Vagrant insecure private key..."; \
		mkdir -p "$(VAGRANT_INSECURE_KEY_DIR)"; \
		curl -fsSL "$(VAGRANT_INSECURE_KEY_URL)" -o "$(VAGRANT_INSECURE_KEY_FILE)"; \
		curl -fsSL "$(VAGRANT_INSECURE_KEY_URL).pub" -o "$(VAGRANT_INSECURE_KEY_FILE).pub"; \
		chmod 600 "$(VAGRANT_INSECURE_KEY_FILE)"; \
	else \
		echo "===> Vagrant insecure key already present: $(VAGRANT_INSECURE_KEY_FILE)"; \
	fi

.PHONY: download-base-image
download-base-image:
	mkdir -p "$(DEBIAN_BASE_BOX_CACHE_DIR)"
	@set -eu; \
	if [ ! -s "$(DEBIAN_BASE_BOX_FILE)" ] || ! qemu-img check -q -f qcow2 "$(DEBIAN_BASE_BOX_FILE)"; then \
		work_dir=$$(mktemp -d "$(DEBIAN_BASE_BOX_CACHE_DIR)/trixie64.XXXXXX"); \
		trap 'rm -rf -- "$$work_dir"' EXIT; \
		trap 'exit 1' HUP INT TERM; \
		echo "===> Downloading debian/trixie64 libvirt box v$(DEBIAN_BASE_BOX_VERSION)..."; \
		curl -fL "$(DEBIAN_BASE_BOX_URL)" -o "$$work_dir/trixie64.box"; \
		echo "===> Extracting QCOW2 from box..."; \
		tar -xOf "$$work_dir/trixie64.box" box.img > "$$work_dir/box.img"; \
		qemu-img check -q -f qcow2 "$$work_dir/box.img"; \
		mv -f -- "$$work_dir/box.img" "$(DEBIAN_BASE_BOX_FILE)"; \
	else \
		echo "===> Base image already cached: $(DEBIAN_BASE_BOX_FILE)"; \
	fi

.PHONY: pfbox
pfbox:	download-vagrant-key download-base-image clean
	PKR_VAR_output_dir="$(RESULT_DIR)/$(BOX_NAME)" \
	PKR_VAR_ansible_group=$(ANSIBLE_GROUP) \
	PKR_VAR_pfserver_name=$(BOX_NAME) \
	PKR_VAR_box_version=$(BOX_VERSION) \
	PKR_VAR_box_description="$(BOX_DESC)" \
	PKR_VAR_pf_version=$(PF_MINOR_RELEASE) \
	PKR_VAR_disk_image_url="file://$(DEBIAN_BASE_BOX_FILE)" \
	PACKER_LOG=$(PACKER_LOG) \
	PACKER_LOG_PATH=$(PACKER_LOG_PATH) \
	packer validate -only="$(BUILD_NAME)" .

	PKR_VAR_output_dir="$(RESULT_DIR)/$(BOX_NAME)" \
	PKR_VAR_ansible_group=$(ANSIBLE_GROUP) \
	PKR_VAR_pfserver_name=$(BOX_NAME) \
	PKR_VAR_box_version=$(BOX_VERSION) \
	PKR_VAR_box_description="$(BOX_DESC)" \
	PKR_VAR_pf_version=$(PF_MINOR_RELEASE) \
	PKR_VAR_disk_image_url="file://$(DEBIAN_BASE_BOX_FILE)" \
	ANSIBLE_FORCE_COLOR=$(ANSIBLE_FORCE_COLOR) \
	PACKER_LOG=$(PACKER_LOG) \
	PACKER_LOG_PATH=$(PACKER_LOG_PATH) \
	$(PACKER_WITH_ANSIBLE) build -only="$(BUILD_NAME)" .

# Debian builds — host-side entry targets: the packer build itself runs inside
# the vagrant-build container (see vagrant-in-docker.sh).
.PHONY: pfdeb13dev
pfdeb13dev:
	BOX_NAME=$@ \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=$(DEV_GROUP) \
	BUILD_NAME="$(DEV_GROUP).qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

.PHONY: pfdeb13stable
pfdeb13stable:
	BOX_NAME=$@ \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=$(STABLE_GROUP) \
	BUILD_NAME="$(STABLE_GROUP).qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Optional Samba AD box for test labs.
.PHONY: pfad13dev
pfad13dev:
	BOX_NAME=$@ \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=ad_dev \
	BUILD_NAME="ad_dev.qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Generic AD dev build — BOX_NAME must be provided externally (e.g. for branch builds)
.PHONY: pfad13dev_generic
pfad13dev_generic:
	$(if $(BOX_NAME),,$(error BOX_NAME is required for pfad13dev_generic))
	BOX_NAME="$(BOX_NAME)" \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=ad_dev \
	BUILD_NAME="ad_dev.qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Dependency-only Debian 13 build — BOX_NAME selects the output namespace.
.PHONY: pfdebian13dev_generic
pfdebian13dev_generic: pfdebian13_dependencies

.PHONY: pfdebian13_dependencies
pfdebian13_dependencies:
	$(if $(BOX_NAME),,$(error BOX_NAME is required for pfdebian13_dependencies))
	BOX_NAME="$(BOX_NAME)" \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=$(DEV_GROUP) \
	BUILD_NAME="$(DEV_GROUP).qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Optional shared node and wireless box.
# ANSIBLE_GROUP is unused by the node_box build (it sets groups directly) but the
# pfserver_name var is required, so a value is still passed.
.PHONY: pfnode13dev
pfnode13dev:
	BOX_NAME=$@ \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=nodes \
	BUILD_NAME="node_box.qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Generic node+wireless build — BOX_NAME must be provided externally (branch/maintenance).
.PHONY: pfnode13dev_generic
pfnode13dev_generic:
	$(if $(BOX_NAME),,$(error BOX_NAME is required for pfnode13dev_generic))
	BOX_NAME="$(BOX_NAME)" \
	BOX_VERSION="$(BOX_VERSION)" \
	BOX_DESC="$(BOX_DESC)" \
	RESULT_DIR="$(RESULT_DIR)" \
	ANSIBLE_GROUP=nodes \
	BUILD_NAME="node_box.qemu.debian-13" \
	./vagrant-in-docker.sh pfbox

# Cleanup
.PHONY: clean
clean:
	rm -rf $(RESULT_DIR)/$(BOX_NAME)

.PHONY: clean_all
clean_all:
	rm -rf $(RESULT_DIR)/

#==============================================================================
# Local tests
#==============================================================================
# dev: make -e pf*dev
# stable: make -e pf*stable
# see containers/vagrant-build/README.md

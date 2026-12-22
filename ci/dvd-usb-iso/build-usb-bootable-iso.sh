#!/bin/bash
# Top-level USB bootable ISO build orchestrator.
#
# Runs the build in stages, with the privileged + tooling-heavy parts
# isolated inside debian:13 containers so the host needs only:
#   - docker (engine + client)
#   - wget (for the base DVD download, on host)
#
# Stage 0 (host):       Download base Debian DVD ISO if not cached
# Stage 1 (host):       Pre-pull PacketFence Docker images (uses host's docker daemon)
# Stage 2 (container):  Build offline APT repository (debootstrap + apt download)
# Stage 3 (container):  Assemble the final hybrid ISO (xorriso)
set -o nounset -o pipefail -o errexit

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
PF_ROOT=$(cd "${SCRIPT_DIR}/../.." && pwd)
source "${SCRIPT_DIR}/../debian-version.conf"

# Configuration
ISO_IN="${ISO_IN:-debian-${DEBIAN_VERSION}-amd64-DVD-1.iso}"
ISO_OUT="${ISO_OUT:-packetfence-usb-installer.iso}"
WORK_DIR="${SCRIPT_DIR}/work"
ISOFILES_DIR="${WORK_DIR}/isofiles"
REPO_DIR="${WORK_DIR}/repo"
DOCKER_IMAGES_DIR="${WORK_DIR}/docker-images"
BUILDER_IMAGE="${BUILDER_IMAGE:-debian:13}"

# Version info
PF_VERSION="${PF_VERSION:-$(cut -d' ' -f2 < "${PF_ROOT}/conf/pf-release")}"
PF_RELEASE="${PF_RELEASE:-$(< "${PF_ROOT}/conf/pf-release")}"
PF_RELEASE_VERSION="${PF_RELEASE_VERSION:-$(sed -r 's/.*\b([0-9]+\.[0-9]+)\.[0-9]+/\1/g' <<< "${PF_RELEASE}")}"

# Docker image tag for PacketFence containers
if [ -z "${TAG_OR_BRANCH_NAME:-}" ]; then
    if [ -n "${CI_COMMIT_REF_SLUG:-}${CI_COMMIT_TAG:-}" ]; then
        # release tag, feature branch pipeline tag, or branch slug: the tag the packages pull
        TAG_OR_BRANCH_NAME=$(sh "${PF_ROOT}/ci/lib/common/image-tag.sh")
        export TAG_OR_BRANCH_NAME
    elif [ -f "${PF_ROOT}/conf/build_id" ]; then
        # shellcheck disable=SC1091
        source "${PF_ROOT}/conf/build_id"
        export TAG_OR_BRANCH_NAME
    elif [ -z "${CI:-}" ] && command -v git >/dev/null 2>&1 && \
         _git_branch=$(git -C "${PF_ROOT}" rev-parse --abbrev-ref HEAD 2>/dev/null) && \
         [ -n "${_git_branch}" ] && [ "${_git_branch}" != "HEAD" ]; then
        # Local build fallback (skipped in CI): derive the tag from the
        # current git branch, slugified the same way GitLab's
        # CI_COMMIT_REF_SLUG is, so 'feature/foo' becomes 'feature-foo'.
        export TAG_OR_BRANCH_NAME=$(echo "${_git_branch}" | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9-]/-/g')
        unset _git_branch
    else
        export TAG_OR_BRANCH_NAME="devel"
    fi
fi

# Fail before the downloads when the packages this ISO installs are not deployed.
DEBIAN_CODENAME="${DEBIAN_CODENAME}" "${PF_ROOT}/ci/lib/common/deployed-repo.sh" --check "${PF_RELEASE_VERSION}" >/dev/null

# Resolve absolute paths used as ISO_IN/ISO_OUT for stage 3
if [[ "${ISO_IN}" != /* ]]; then ISO_IN="${SCRIPT_DIR}/${ISO_IN}"; fi
if [[ "${ISO_OUT}" != /* ]]; then ISO_OUT="${SCRIPT_DIR}/${ISO_OUT}"; fi

# Export so step scripts inherit
export WORK_DIR ISOFILES_DIR REPO_DIR DOCKER_IMAGES_DIR
# The service images this pipeline built, if any (predownload-docker-images.sh saves them as TAG_OR_BRANCH_NAME).
if [ -n "${CI_COMMIT_REF_SLUG:-}" ] && [ -z "${PIPELINE_IMAGE_TAG:-}" ]; then
    PIPELINE_IMAGE_TAG=$(sh "${PF_ROOT}/ci/lib/common/pipeline-image-tag.sh")
fi
export PF_VERSION PF_RELEASE PF_RELEASE_VERSION TAG_OR_BRANCH_NAME PIPELINE_IMAGE_TAG
export ISO_IN ISO_OUT BUILDER_IMAGE

if ! command -v docker >/dev/null 2>&1; then
    echo "ERROR: docker command not found. Install Docker Engine to use this build." >&2
    exit 1
fi

# Optional: clean work directory unless SKIP_CLEAN=1
if [ "${SKIP_CLEAN:-0}" != "1" ]; then
    echo "===> Cleaning work directory (set SKIP_CLEAN=1 to keep)"
    if [ -d "${WORK_DIR}" ]; then
        chmod -R +w "${WORK_DIR}" 2>/dev/null || true
        rm -rf "${WORK_DIR}"
    fi
else
    echo "===> Keeping existing work directory (SKIP_CLEAN=1)"
fi

mkdir -p "${WORK_DIR}" "${ISOFILES_DIR}" "${REPO_DIR}" "${DOCKER_IMAGES_DIR}"

echo "=============================================="
echo "USB Bootable ISO build"
echo "=============================================="
echo "PF_VERSION:           ${PF_VERSION}"
echo "PF_RELEASE:           ${PF_RELEASE}"
echo "PF_RELEASE_VERSION:   ${PF_RELEASE_VERSION}"
echo "TAG_OR_BRANCH_NAME:   ${TAG_OR_BRANCH_NAME}"
echo "BUILDER_IMAGE:        ${BUILDER_IMAGE}"
echo "ISO_IN:               ${ISO_IN}"
echo "ISO_OUT:              ${ISO_OUT}"
echo "WORK_DIR:             ${WORK_DIR}"
echo "=============================================="

# Stage 0: Base Debian DVD ISO (host, wget)
echo ""
echo "===> Stage 0: Base Debian DVD ISO"
if ! [ -f "${ISO_IN}" ]; then
    if ! command -v wget >/dev/null 2>&1; then
        echo "ERROR: wget not found on host (needed to fetch base DVD)." >&2
        exit 1
    fi
    BASE_NAME=$(basename "${ISO_IN}")
    echo "Downloading ${BASE_NAME}... (~3.8 GB, several minutes)"
    # cdimage serves the current point release under release/ and moves it to
    # archive/ once a newer one ships, so try both. Stage in a .part file and
    # only rename after the checksum matches: wget -O leaves a zero-byte file
    # behind on failure, which the -f test above would treat as a cached ISO.
    fetched=no
    for tree in release archive; do
        if wget --progress=dot:giga \
            "https://cdimage.debian.org/cdimage/${tree}/${DEBIAN_VERSION}/amd64/iso-dvd/${BASE_NAME}" \
            -O "${ISO_IN}.part"; then
            fetched=yes
            break
        fi
    done
    if [ "${fetched}" != yes ]; then
        rm -f "${ISO_IN}.part"
        echo "ERROR: could not fetch ${BASE_NAME} from cdimage.debian.org (tried release/ and archive/)." >&2
        exit 1
    fi
    # Plain HTTPS with no signature check, so verify against ci/debian-version.conf.
    if ! echo "${DEBIAN_DVD1_SHA256}  ${ISO_IN}.part" | sha256sum -c -; then
        rm -f "${ISO_IN}.part"
        echo "ERROR: checksum mismatch on ${BASE_NAME}; refusing to build." >&2
        exit 1
    fi
    mv "${ISO_IN}.part" "${ISO_IN}"
    echo "Base ISO: $(du -h "${ISO_IN}" | cut -f1)"
else
    echo "Base ISO already present: ${ISO_IN} ($(du -h "${ISO_IN}" | cut -f1))"
fi

# Stage 1: Pre-pull Docker images (host)
echo ""
"${SCRIPT_DIR}/step1-pull-docker-images.sh"

# Stage 2: Build offline APT repository (container)
echo ""
"${SCRIPT_DIR}/step2-create-local-repo.sh"

# Stage 3: Assemble final ISO (container)
echo ""
"${SCRIPT_DIR}/step3-assemble-iso.sh"

echo ""
echo "=============================================="
echo "Build complete!"
echo "Output: ${ISO_OUT}"
[ -f "${ISO_OUT}" ] && echo "Size:   $(du -h "${ISO_OUT}" | cut -f1)"
echo "=============================================="

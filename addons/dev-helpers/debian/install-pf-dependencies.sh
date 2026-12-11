#!/bin/bash
set -o nounset -o pipefail -o errexit

export DEBIAN_FRONTEND=noninteractive

# syntax: pkg1|pkg2|pkg3
PKGS_TO_EXCLUDE=${PKGS_TO_EXCLUDE:-packetfence}

# This script will install all PacketFence runtime dependencies

# https://askubuntu.com/a/791865
apt-install-depends() {
    local pkg="$1"
    # Match the package name only: the rest of the Inst line holds the repo host
    apt-get install -s "$pkg" | egrep -v "^Inst [^ ]*($PKGS_TO_EXCLUDE)" \
        | sed -n \
          -e "/^Inst $pkg /d" \
          -e 's/^Inst \([^ ]\+\) .*$/\1/p' \
        | xargs apt-get -qq --no-install-recommends install -y
}

# Resolve the runtime dependencies from the source tree before a release exists.
# Skipped: the packages built from this control file (not released yet) and the
# names matching PKGS_TO_EXCLUDE as a whole (anchored), so that "packetfence"
# leaves packetfence-perl and its version constraint in place.
apt-install-control-depends() {
    local dependencies
    dependencies=$(awk -v exclude="^($PKGS_TO_EXCLUDE)\$" '
        FNR == NR { if (/^Package: /) built[$2] = 1; next }
        NF == 0 { package = ""; field = 0; next }
        /^Package: / { package = $2 }
        package != "packetfence" || /^#/ { next }
        /^(Pre-)?Depends:/ {
            field = 1
            sub(/^[^:]+:[[:blank:]]*/, "")
            dependencies = dependencies " " $0
            next
        }
        /^[^[:blank:]]/ { field = 0 }
        field { dependencies = dependencies " " $0 }
        END {
            count = split(dependencies, groups, ",")
            for (i = 1; i <= count; i++) {
                alternatives = split(groups[i], candidates, /[|]/)
                group = ""
                for (j = 1; j <= alternatives; j++) {
                    candidate = candidates[j]
                    gsub(/^[[:space:]]+|[[:space:]]+$/, "", candidate)
                    if (!match(candidate, /^[a-z0-9][a-z0-9+.-]*/))
                        continue
                    name = substr(candidate, 1, RLENGTH)
                    if (!(name in built) && name !~ exclude)
                        group = group (group ? " | " : "") candidate
                }
                if (group)
                    result = result (result ? ", " : "") group
            }
            if (!result) exit 1
            print result
        }
    ' "$1" "$1")
    apt-get --no-install-recommends satisfy -y "$dependencies"
}

declare -p PKGS_TO_EXCLUDE
apt-get -qq update
if [[ $# -gt 0 ]]; then
    apt-install-control-depends "$1"
else
    apt-install-depends packetfence
fi

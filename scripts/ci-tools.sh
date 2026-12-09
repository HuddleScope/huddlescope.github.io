#!/usr/bin/env bash
# ci-tools.sh — build, cache-key and verify the pinned tool binaries
# (issue #435 / CI-PERF-02).
#
# Groups:
#   hugo  Hugo, pinned in tools/hugo/go.mod (issue #289).
#   lint  golangci-lint, gosec and govulncheck, pinned in tools/ci-tools.txt.
#
# Commands:
#   ci-tools.sh key GROUP           Print the exact cache key for GROUP: Go
#                                   toolchain, OS/architecture, build
#                                   settings and a hash of the group's pins.
#   ci-tools.sh paths GROUP DIR     Print the executable paths of GROUP in DIR,
#                                   one per line (what the CI cache stores).
#   ci-tools.sh verify GROUP DIR    Exit 0 only if every GROUP binary in DIR
#                                   exists and its embedded build info matches
#                                   the pin, the active Go toolchain, this
#                                   platform and the build settings below.
#   ci-tools.sh install GROUP DIR   Keep the binaries that verify, rebuild the
#                                   rest, then verify again (fails if any
#                                   binary still does not match).
#   ci-tools.sh versions            Print every pinned tool version.
#
# A binary restored from a cache is never trusted by its key alone: verify
# reads its build info (`go version -m`), so a stale or foreign binary is
# rebuilt instead of silently passing. Only executables are produced; no
# credentials or module caches are involved. CI wires this up through
# .github/actions/setup-ci-tool; `make tools` uses it locally.

set -euo pipefail

root="${CI_TOOLS_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
manifest="$root/tools/ci-tools.txt"
hugo_mod="$root/tools/hugo/go.mod"
hugo_sum="$root/tools/hugo/go.sum"
hugo_pkg="github.com/gohugoio/hugo"

# Bump to invalidate every tool cache when the layout or checks change.
schema=1
# Build settings of every tool binary. Static, reproducible binaries do not
# depend on the runner image's C library. Both are part of the cache key and
# are checked in each binary's build info.
export CGO_ENABLED=0
build_flags="-trimpath"

die() {
	echo "ci-tools: $*" >&2
	exit 1
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum | cut -d' ' -f1
	else
		shasum -a 256 | cut -d' ' -f1
	fi
}

# manifest_entries prints "name package version" for each pinned lint tool.
manifest_entries() {
	[ -f "$manifest" ] || die "missing $manifest"
	awk '!/^[[:space:]]*#/ && NF > 0 {
		if (NF != 3) { printf "ci-tools: bad line in tools/ci-tools.txt: %s\n", $0 > "/dev/stderr"; exit 1 }
		print $1, $2, $3
	}' "$manifest"
}

hugo_version() {
	[ -f "$hugo_mod" ] || die "missing $hugo_mod"
	awk -v pkg="$hugo_pkg" '
		$1 == "require" && $2 == pkg { print $3; exit }
		$1 == pkg && $2 ~ /^v/ { print $2; exit }
	' "$hugo_mod"
}

# entries GROUP prints "name package version" for each tool of GROUP.
entries() {
	case "$1" in
	hugo)
		local v
		v=$(hugo_version)
		[ -n "$v" ] || die "no $hugo_pkg requirement in tools/hugo/go.mod"
		echo "hugo $hugo_pkg $v"
		;;
	lint) manifest_entries ;;
	*) die "unknown group '$1' (want hugo or lint)" ;;
	esac
}

key() {
	local group="$1" fp
	fp=$(
		{
			echo "schema=$schema group=$group CGO_ENABLED=$CGO_ENABLED flags=$build_flags"
			go env GOVERSION GOOS GOARCH GOAMD64 GOARM64 GOFLAGS
			entries "$group"
			if [ "$group" = hugo ]; then
				# Hugo's dependency graph moves with its go.mod/go.sum.
				cat "$hugo_mod" "$hugo_sum"
			fi
		} | sha256
	)
	echo "ci-tools-${group}-$(go env GOOS)-$(go env GOARCH)-$(go env GOVERSION)-${fp:0:24}"
}

paths() {
	local group="$1" dir="$2" name _pkg _ver
	while read -r name _pkg _ver; do
		echo "$dir/$name"
	done < <(entries "$group")
}

# verify_one NAME PACKAGE VERSION FILE: reasons for a mismatch go to stderr.
verify_one() {
	local name="$1" pkg="$2" ver="$3" file="$4" info got
	if [ ! -x "$file" ]; then
		echo "ci-tools: $name: missing $file" >&2
		return 1
	fi
	if ! info=$(go version -m "$file" 2>/dev/null); then
		echo "ci-tools: $name: no Go build info in $file" >&2
		return 1
	fi
	local want_go want_os want_arch
	want_go=$(go env GOVERSION)
	want_os=$(go env GOOS)
	want_arch=$(go env GOARCH)
	got=$(head -1 <<<"$info")
	got="${got##*: }"
	[ "$got" = "$want_go" ] || { echo "ci-tools: $name: built with $got, want $want_go" >&2; return 1; }
	got=$(awk '$1 == "path" { print $2 }' <<<"$info")
	[ "$got" = "$pkg" ] || { echo "ci-tools: $name: package $got, want $pkg" >&2; return 1; }
	# The main module of every tool binary, Hugo included (built from
	# tools/hugo/go.mod, the build info still names Hugo's own module).
	got=$(awk '$1 == "mod" { print $3 }' <<<"$info")
	[ "$got" = "$ver" ] || { echo "ci-tools: $name: version ${got:-unknown}, want $ver" >&2; return 1; }
	local setting
	for setting in "GOOS=$want_os" "GOARCH=$want_arch" "CGO_ENABLED=$CGO_ENABLED" "-trimpath=true"; do
		if ! awk -v s="$setting" '$1 == "build" && $2 == s { found = 1 } END { exit !found }' <<<"$info"; then
			echo "ci-tools: $name: build setting $setting missing" >&2
			return 1
		fi
	done
	return 0
}

verify() {
	local group="$1" dir="$2" name pkg ver status=0
	while read -r name pkg ver; do
		verify_one "$name" "$pkg" "$ver" "$dir/$name" || status=1
	done < <(entries "$group")
	return "$status"
}

build_one() {
	local name="$1" pkg="$2" ver="$3" dir="$4"
	rm -f "$dir/$name"
	echo "ci-tools: building $name $ver"
	if [ "$name" = hugo ]; then
		(cd "$root" && go build $build_flags -modfile="$hugo_mod" -o "$dir/hugo" "$pkg")
	else
		GOBIN="$dir" go install $build_flags "$pkg@$ver"
	fi
}

install() {
	local group="$1" dir="$2" name pkg ver built=0 start
	start=$(date +%s)
	mkdir -p "$dir"
	dir=$(cd "$dir" && pwd)
	while read -r name pkg ver; do
		if verify_one "$name" "$pkg" "$ver" "$dir/$name" 2>/dev/null; then
			echo "ci-tools: $name $ver verified in $dir"
		else
			verify_one "$name" "$pkg" "$ver" "$dir/$name" || true
			build_one "$name" "$pkg" "$ver" "$dir"
			built=$((built + 1))
		fi
	done < <(entries "$group")
	verify "$group" "$dir" || die "$group binaries in $dir do not match their pins after building"
	echo "ci-tools: $group ready in $dir ($built built, $(($(date +%s) - start)) s)"
}

cmd="${1:-}"
shift || true
case "$cmd" in
key) [ "$#" -eq 1 ] || die "usage: ci-tools.sh key GROUP"; key "$1" ;;
paths) [ "$#" -eq 2 ] || die "usage: ci-tools.sh paths GROUP DIR"; paths "$1" "$2" ;;
verify) [ "$#" -eq 2 ] || die "usage: ci-tools.sh verify GROUP DIR"; verify "$1" "$2" ;;
install) [ "$#" -eq 2 ] || die "usage: ci-tools.sh install GROUP DIR"; install "$1" "$2" ;;
versions) entries hugo; entries lint ;;
*)
	sed -n '2,27p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac

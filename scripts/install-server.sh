#!/bin/sh
# Installs the server build of Kova for the current user, without root, on
# Linux or macOS: kovad and the kova command in ~/.local/lib/kova, the
# command in ~/.local/bin, and kovad as a service of the user's (systemd's
# or launchd's), so that Kova on another machine shows this one's sessions
# (Settings › Hosts). Windows has install-server.ps1.
#
#   curl -fsSL https://github.com/cuikaipeng/kero/releases/latest/download/install-server.sh | sh
#   sh install-server.sh [--version 2.1.0] [--no-service] [--dry-run]
#   sh install-server.sh --uninstall
#
# The release workflow writes the version of its release in place of
# @VERSION@. $KOVA_RELEASES names a mirror of the releases, as kova daemon
# update takes it.
set -eu

repo=cuikaipeng/kero
version='@VERSION@'
lib="$HOME/.local/lib/kova"
bin="$HOME/.local/bin"
# The file that tells an install of this script's, which updates itself.
marker=.kova-server

usage() {
	cat <<EOF
Usage: sh install-server.sh [--version VERSION] [--no-service] [--dry-run]
       sh install-server.sh --uninstall

Installs the server build of Kova in $lib, the kova command in $bin, and
runs kovad as a service: systemd's on Linux, launchd's on macOS
(--no-service: kovad starts as Kova connects). --uninstall removes them, and leaves your settings and data in
~/.config/kova.
EOF
}

fail() {
	echo "install-server.sh: $*" >&2
	exit 1
}

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO- "$1"
	else
		fail "downloading Kova needs curl or wget"
	fi
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

# glibcVersion is this host's glibc, or nothing on a host that tells no
# GNU libc's version, as musl's does not.
glibcVersion() {
	v="$(getconf GNU_LIBC_VERSION 2>/dev/null | cut -d' ' -f2)"
	if [ -n "$v" ]; then
		echo "$v"
		return 0
	fi
	ldd --version 2>/dev/null | sed -n 's/.*(GNU libc) \([0-9][0-9.]*\)$/\1/p'
}

# glibcAtLeast reports whether version is at least major.minor, or true
# when version is no version to compare.
glibcAtLeast() { # version major minor
	major="${1%%.*}"
	minor=0
	case "$1" in
	*.*)
		minor="${1#*.}"
		minor="${minor%%.*}"
		;;
	esac
	[ -n "$major" ] || return 0
	[ -n "$minor" ] || minor=0
	case "$major$minor" in
	*[!0-9]*) return 0 ;;
	esac
	if [ "$major" -gt "$2" ]; then
		return 0
	fi
	if [ "$major" -lt "$2" ]; then
		return 1
	fi
	[ "$minor" -ge "$3" ]
}

# ours reports whether a path is a link to this install's kova.
ours() {
	[ -L "$1" ] && [ "$(readlink "$1")" = "$lib/kova" ]
}

uninstall() {
	if [ -x "$lib/kova" ]; then
		"$lib/kova" daemon uninstall-service >/dev/null 2>&1 || true
		"$lib/kova" daemon stop >/dev/null 2>&1 || true
	fi
	for link in "$bin/kova" "$HOME/.config/kova/bin/kova"; do
		if ours "$link"; then
			rm -f "$link"
		fi
	done
	rm -rf "$lib"
	echo "Removed Kova from $lib. Your settings and data stay in ~/.config/kova."
}

main() {
	service=1
	dry_run=0
	while [ $# -gt 0 ]; do
		case "$1" in
		--version)
			[ $# -ge 2 ] || fail "--version needs a version"
			version="${2#v}"
			shift
			;;
		--version=*)
			version="${1#--version=}"
			version="${version#v}"
			;;
		--no-service) service=0 ;;
		--dry-run) dry_run=1 ;;
		--uninstall)
			uninstall
			return
			;;
		-h | --help)
			usage
			return
			;;
		*)
			usage >&2
			exit 2
			;;
		esac
		shift
	done

	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "the server build of Kova is for Linux, macOS and Windows (install-server.ps1), not $(uname -s)" ;;
	esac
	[ "$(id -u)" != 0 ] || fail "run this as the user whose sessions Kova runs, not as root"
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "Kova is not made for $(uname -m)" ;;
	esac
	# libghostty-vt, the terminal the sessions run in, is built for glibc
	# 2.28 (docs/remote.md#limits): a host before that takes a server
	# whose sessions fail to start with GLIBC_2.27 not found. A host that
	# tells no version, as musl's does not, is left to its sessions.
	if [ "$os" = linux ]; then
		v="$(glibcVersion)"
		if [ -n "$v" ] && ! glibcAtLeast "$v" 2 28; then
			fail "this host's glibc is $v: the server build of Kova needs 2.28 or later (docs/remote.md#limits)"
		fi
	fi
	case "$version" in
	@*) # This script, run from the repository: the latest release.
		version="$(fetch "https://api.github.com/repos/$repo/releases/latest" | sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -n 1)"
		[ -n "$version" ] || fail "could not find Kova's latest release"
		;;
	esac
	case "$version" in
	*[!0-9A-Za-z.-]* | '') fail "$version is not a version of Kova" ;;
	esac

	name="kova-server-$version-$os-$arch.tar.gz"
	url="${KOVA_RELEASES:-https://github.com/$repo/releases/download}/v$version/$name"
	work="$(mktemp -d)"
	staging="$lib.new"
	trap 'rm -rf "$work" "$staging"' EXIT
	trap 'exit 1' HUP INT TERM

	echo "Downloading Kova $version for $os/$arch"
	fetch "$url" >"$work/$name" || fail "could not download $url"
	fetch "$url.sha256" >"$work/$name.sha256" || fail "could not download $url.sha256"
	want="$(cut -d' ' -f1 <"$work/$name.sha256")"
	[ "$(sha256 "$work/$name")" = "$want" ] || fail "$name is not the release's: its SHA-256 differs"
	tar -tzf "$work/$name" >"$work/names" || fail "$name is not a .tar.gz archive"
	if grep -Eq '^/|(^|/)\.\.(/|$)' "$work/names"; then
		fail "$name holds files outside it"
	fi

	if [ "$dry_run" = 1 ]; then
		echo "would install Kova $version in $lib, link $bin/kova, and run kovad as a service: $service"
		return
	fi

	upgrade=0
	if [ -x "$lib/kova" ]; then
		upgrade=1
	fi
	echo "Installing in $lib"
	rm -rf "$staging"
	mkdir -p "$staging"
	tar -xzf "$work/$name" -C "$staging"
	[ -x "$staging/kova" ] || fail "$name holds no kova"
	"$staging/kova" version >/dev/null || fail "the kova of $name does not run here"
	: >"$staging/$marker"
	# The whole directory at once, so that no file of another version stays.
	rm -rf "$lib.old"
	if [ -d "$lib" ]; then
		mv "$lib" "$lib.old"
	fi
	mkdir -p "$(dirname "$lib")"
	mv "$staging" "$lib"
	rm -rf "$lib.old"

	mkdir -p "$bin"
	if [ -e "$bin/kova" ] || [ -L "$bin/kova" ]; then
		if ! ours "$bin/kova"; then
			echo "Left $bin/kova as it is, which is not this install's. Kova reaches this machine with the address me@host?kova=$lib/kova"
		fi
	else
		ln -s "$lib/kova" "$bin/kova"
	fi
	case ":$PATH:" in
	*":$bin:"*) ;;
	*) echo "Add $bin to your PATH to run kova, in your shell's profile: export PATH=\"\$HOME/.local/bin:\$PATH\"" ;;
	esac

	# The service: systemd's user unit, or launchd's agent, which runs in
	# the session of the user logged in at the Mac.
	if [ "$os" = darwin ]; then
		unit="$HOME/Library/LaunchAgents/app.kova.kovad.plist"
		manager() { launchctl print "gui/$(id -u)" >/dev/null 2>&1; }
	else
		unit="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/kovad.service"
		manager() { command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; }
	fi
	if [ "$upgrade" = 1 ] && "$lib/kova" daemon status 2>/dev/null | grep -q '^kovad [0-9][0-9]* running'; then
		# Never a restart unasked: it would end the programs of the sessions.
		echo "kovad runs the version of before until it restarts: kova daemon restart (its sessions start again, the programs in them end)."
	elif [ -f "$unit" ]; then
		: # The service runs this install's kova as it starts.
	elif [ "$service" = 1 ] && manager; then
		"$lib/kova" daemon install-service || echo "kovad does not run as a service: Kova starts it as it connects."
	else
		echo "kovad starts as Kova connects. To keep it running with the machine: kova daemon install-service"
	fi

	echo
	echo "Kova $version is installed. In Kova on your computer, add this machine in Settings › Hosts:"
	echo "  $(id -un)@$(uname -n)"
	echo "or from its command line: kova hosts add $(uname -n | cut -d. -f1) $(id -un)@$(uname -n)"
}

# All of it read before any of it runs, as a download cut short could stop
# anywhere.
main "$@"

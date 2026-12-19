#!/bin/sh
# Renames mygo build's platform-ambiguous desktop installers on a GitHub
# release so every installer filename explicitly includes its OS (macos,
# windows, linux), then updates install.ps1 and SHA256SUMS to match.
#
#   sh scripts/rename-release-assets.sh <tag> [owner/repo]
#
# Idempotent: running it again on an already-renamed release is a safe no-op.
set -eu

tag="${1:?usage: sh scripts/rename-release-assets.sh <tag> [owner/repo]}"
repo="${2:-${GITHUB_REPOSITORY:-cuikaipeng/kova}}"
version="${tag#v}"

map_name() {
	case "$1" in
	kova-*-macos-*.dmg) echo "$1" ;;
	kova-*-arm64.dmg) echo "kova-$version-macos-arm64.dmg" ;;
	kova-*-amd64.dmg) echo "kova-$version-macos-amd64.dmg" ;;
	kova-setup-*-amd64.exe) echo "kova-$version-windows-amd64-setup.exe" ;;
	kova-setup-*-arm64.exe) echo "kova-$version-windows-arm64-setup.exe" ;;
	kova_*_amd64.deb) echo "kova-$version-linux-amd64.deb" ;;
	kova_*_arm64.deb) echo "kova-$version-linux-arm64.deb" ;;
	kova-*-1.x86_64.rpm) echo "kova-$version-linux-x86_64.rpm" ;;
	kova-*-1.aarch64.rpm) echo "kova-$version-linux-aarch64.rpm" ;;
	*) echo "$1" ;;
	esac
}

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

gh release view "$tag" --repo "$repo" --json assets >"$tmp/assets.json"

tab="$(printf '\t')"
jq -r '.assets[] | "\(.apiUrl)\t\(.name)"' "$tmp/assets.json" | while IFS="$tab" read -r api_url old_name; do
	new_name="$(map_name "$old_name")"
	if [ "$new_name" != "$old_name" ]; then
		echo "Renaming $old_name -> $new_name"
		gh api -X PATCH "$api_url" -f name="$new_name" >/dev/null
	fi
done

gh release download "$tag" --repo "$repo" -p 'install.ps1' -p 'SHA256SUMS' -D "$tmp" --clobber

# Patch install.ps1 using literal string matching (portable across BSD awk, mawk, and gawk)
# so it finds kova-<version>-windows-<arch>-setup.exe in SHA256SUMS.
awk '
BEGIN {
	sq = sprintf("%c", 39)
	old1 = "$setupPrefix = " sq "kova-setup-" sq
	new1 = "$setupPrefix = " sq "kova-" sq
	old2 = "(\\S+)-" sq " + $arch + " sq "\\.exe)$"
	new2 = "(\\S+)-windows-" sq " + $arch + " sq "-setup\\.exe)$"
}
{
	if ((i = index($0, old1)) > 0) {
		$0 = substr($0, 1, i - 1) new1 substr($0, i + length(old1))
	}
	if ((i = index($0, old2)) > 0) {
		$0 = substr($0, 1, i - 1) new2 substr($0, i + length(old2))
	}
	print
}
' "$tmp/install.ps1" >"$tmp/install.ps1.new"
mv "$tmp/install.ps1.new" "$tmp/install.ps1"

grep -Fq "\$setupPrefix = 'kova-'" "$tmp/install.ps1" || {
	echo "error: failed to patch \$setupPrefix in install.ps1" >&2
	exit 1
}
grep -Fq "(\\S+)-windows-' + \$arch + '-setup\\.exe)\$" "$tmp/install.ps1" || {
	echo "error: failed to patch installer regex in install.ps1" >&2
	exit 1
}

ps1_sum="$(sha256_file "$tmp/install.ps1")"

: >"$tmp/SHA256SUMS.new"
while IFS= read -r line; do
	[ -n "$line" ] || continue
	hash="${line%% *}"
	rest="${line#* }"
	name="${rest# }"
	mapped="$(map_name "$name")"
	if [ "$mapped" = "install.ps1" ]; then
		hash="$ps1_sum"
	fi
	printf '%s  %s\n' "$hash" "$mapped" >>"$tmp/SHA256SUMS.new"
done <"$tmp/SHA256SUMS"

LC_ALL=C sort -k2,2 "$tmp/SHA256SUMS.new" >"$tmp/SHA256SUMS"

gh release upload "$tag" --repo "$repo" --clobber "$tmp/install.ps1" "$tmp/SHA256SUMS"
echo "Updated install.ps1 and SHA256SUMS on $repo $tag"

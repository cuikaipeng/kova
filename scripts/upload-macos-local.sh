#!/bin/sh
# Builds macOS Apple Silicon (arm64) and Intel (amd64) installers locally on a
# Mac and uploads them to an existing draft GitHub release, for when GitHub
# Actions macOS runners queue for too long.
#
#   sh scripts/upload-macos-local.sh [tag] [owner/repo]
#
# When MYGO_UPDATER_PRIVATE_KEY is set, mygo build also signs and uploads
# update-darwin-*.json and delta patches. Without it, the script builds and
# uploads ad-hoc-signed DMGs and updates SHA256SUMS on the draft release.
set -eu

if [ "$(uname -s)" != "Darwin" ]; then
	echo "error: scripts/upload-macos-local.sh must run on macOS" >&2
	exit 1
fi

version="$(jq -r .version mygo.json)"
tag="${1:-v$version}"
repo="${2:-cuikaipeng/kova}"
if [ "$tag" != "v$version" ]; then
	echo "error: tag $tag does not match mygo.json version v$version" >&2
	exit 1
fi

draft="$(gh release view "$tag" --repo "$repo" --json isDraft --jq .isDraft 2>/dev/null || true)"
if [ "$draft" != "true" ]; then
	echo "error: $repo $tag must already exist as a draft release (got isDraft=$draft)" >&2
	exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
	echo "Building and uploading macOS installers + signed updates for $tag..."
	go tool mygo build -platform "darwin/arm64,darwin/amd64" -o "$tmp/out" -upload
	sh scripts/rename-release-assets.sh "$tag" "$repo"
	exit 0
fi

echo "Building macOS DMGs locally for $tag (without MYGO_UPDATER_PRIVATE_KEY)..."
go tool mygo build -platform "darwin/arm64,darwin/amd64" -o "$tmp/out"

arm_src="$tmp/out/darwin-arm64/kova-$version-arm64.dmg"
amd_src="$tmp/out/darwin-amd64/kova-$version-amd64.dmg"
arm_dst="$tmp/kova-$version-macos-arm64.dmg"
amd_dst="$tmp/kova-$version-macos-amd64.dmg"
cp "$arm_src" "$arm_dst"
cp "$amd_src" "$amd_dst"

gh release upload "$tag" --repo "$repo" --clobber "$arm_dst" "$amd_dst"

arm_sum="$(shasum -a 256 "$arm_dst" | awk '{print $1}')"
amd_sum="$(shasum -a 256 "$amd_dst" | awk '{print $1}')"

if gh release download "$tag" --repo "$repo" -p 'SHA256SUMS' -D "$tmp" --clobber 2>/dev/null; then
	grep -Ev "  kova-$version-(macos-)?(arm64|amd64)\\.dmg\$" "$tmp/SHA256SUMS" >"$tmp/SHA256SUMS.new" || true
else
	: >"$tmp/SHA256SUMS.new"
fi
printf '%s  %s\n' "$arm_sum" "kova-$version-macos-arm64.dmg" >>"$tmp/SHA256SUMS.new"
printf '%s  %s\n' "$amd_sum" "kova-$version-macos-amd64.dmg" >>"$tmp/SHA256SUMS.new"
LC_ALL=C sort -k2,2 "$tmp/SHA256SUMS.new" >"$tmp/SHA256SUMS"

gh release upload "$tag" --repo "$repo" --clobber "$tmp/SHA256SUMS"
echo "Uploaded kova-$version-macos-arm64.dmg, kova-$version-macos-amd64.dmg, and updated SHA256SUMS."
echo "Note: MYGO_UPDATER_PRIVATE_KEY was not set, so macOS in-app auto-update manifests (update-darwin-*.json) were not generated."

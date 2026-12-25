# Releasing Kova

The Release workflow (`.github/workflows/release.yml`) builds Kova for
macOS, Windows, and Linux, builds and signs `kova-server` for every
platform, runs the test suite, and populates a draft GitHub release.
Publishing the draft releases it.

## Steps

1. Pick the version: a patch (`0.2.2` → `0.2.3`) for fixes and small
   changes, a minor for features.
2. Set it in `mygo.json` (`"version"`).
3. Add its section to the top of `CHANGELOG.md`: what changed since the
   last release (`git log vX.Y.Z..HEAD`), written for Kova users.
4. Commit both as `Release vX.Y.Z` and push `main`:

   ```sh
   git commit -am "Release vX.Y.Z"
   git push origin main
   ```

5. Trigger the Release workflow on `main` via `workflow_dispatch` (which
   replaces any existing draft for `vX.Y.Z`, moves the tag to `HEAD`, and
   starts the build). Do **not** use `gh run rerun --failed` on
   `release.yml` — rerunning failed jobs with the reusable `server.yml`
   workflow can hang in `queued`.

   ```sh
   gh workflow run release.yml --repo cuikaipeng/kova --ref main
   gh run list --repo cuikaipeng/kova --workflow release.yml --limit 1
   gh run watch <run id> --repo cuikaipeng/kova --exit-status
   ```

6. **macOS runner queue fallback (prefer GitHub Actions; fall back locally after 5 minutes):**
   - Always try GitHub Actions first so macOS gets both `.dmg` installers
     and signed in-app auto-update packages (`update-darwin-*.json` and
     `.delta` patches).
   - Once the `macOS` job starts queuing, wait up to **5 minutes** for a
     runner. If it acquires a runner in time, let GitHub Actions finish.
   - If the `macOS` job is still `queued` after **5 minutes**, stop
     waiting: cancel the stuck run, re-run `release.yml` with
     `skip_macos=true` (Ubuntu/Windows + `kova-server` finish in ~3–4
     minutes), and build/upload the macOS `.dmg` installers locally on a
     Mac:

     ```sh
     gh run cancel <stuck run id> --repo cuikaipeng/kova
     gh workflow run release.yml --repo cuikaipeng/kova --ref main -f skip_macos=true
     # Once the draft release is ready (or after CI finishes):
     sh scripts/upload-macos-local.sh vX.Y.Z cuikaipeng/kova
     ```

     Without a local `MYGO_UPDATER_PRIVATE_KEY`, the local fallback ships
     ad-hoc-signed `kova-X.Y.Z-macos-arm64.dmg` and
     `kova-X.Y.Z-macos-amd64.dmg` (and updates `SHA256SUMS`), without
     `update-darwin-*.json`.

7. Sync local tags and publish the draft release (`Kova vX.Y.Z`) with the
   Downloads table, What's Changed from `CHANGELOG.md`, and the macOS
   `xattr -cr /Applications/Kova.app` note:

   ```sh
   git fetch origin --tags --force
   gh release edit vX.Y.Z --repo cuikaipeng/kova --draft=false --title "Kova vX.Y.Z" --notes "..."
   ```

   If a job failed for a code/packaging reason, leave the draft
   unpublished and report what failed. A published release stays as it is.

The tag must match `mygo.json`'s version, or the run stops at its first
job. Kova is released, so changes keep older apps, `kovad`s, and config
files working: `proto.Version` goes up only for a breaking change to the
protocol, not for a new optional field or frame.

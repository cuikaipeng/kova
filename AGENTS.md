# Kova

- **Cutting a release**: follow [RELEASING.md](RELEASING.md).
  - Trigger `.github/workflows/release.yml` via `workflow_dispatch` on `main` (`gh workflow run release.yml --repo cuikaipeng/kova --ref main`). Never use `gh run rerun --failed` on `release.yml` (can hang in `queued` with reusable `server.yml`).
  - **macOS runner queue fallback**: Always prefer GitHub Actions first, but if the `macOS` job stays `queued` for more than **5 minutes**, stop waiting — cancel the stuck run, re-trigger with `-f skip_macos=true`, and build/upload the macOS `.dmg` installers locally via `sh scripts/upload-macos-local.sh`.

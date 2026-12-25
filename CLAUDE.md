# Kova

- Cutting a release: follow [RELEASING.md](RELEASING.md). Trigger `release.yml` via `workflow_dispatch` on `main` (never `gh run rerun --failed`); prefer GitHub Actions, but if the `macOS` job stays `queued` for more than 5 minutes, cancel it, re-run with `-f skip_macos=true`, and build/upload the macOS DMGs locally via `sh scripts/upload-macos-local.sh`.

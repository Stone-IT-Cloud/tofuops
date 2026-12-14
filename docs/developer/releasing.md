# Releasing

This guide explains how a merge to `main` becomes a tagged release with binaries for linux, macOS and Windows, what you must do to control the version bump, and how to verify a downloaded artifact.

## Every merge to main releases

`.github/workflows/release.yml` triggers on a completed `CI` run on `main` (and never on a red one), and can also be started by hand with `workflow_dispatch`. It performs four steps:

1. Checks out `main` with full history and tags.
2. Computes the next version with `scripts/next-release-version.sh`.
3. Creates an annotated tag `vX.Y.Z` on `HEAD` and pushes it.
4. Runs `goreleaser release --clean` (goreleaser v2) with `GITHUB_TOKEN`, which builds the artifacts and publishes the GitHub Release.

## The version bump

The script reads the latest tag (`git tag --list 'v*' --sort=-v:refname`), defaults to `v0.0.0` when the repository has no tag yet, and bumps:

- **patch** by default (`v0.3.4` becomes `v0.3.5`),
- **minor** when the merged pull request carries the label `release:minor` (`v0.3.4` becomes `v0.4.0`),
- **major** when it carries `release:major` (`v0.3.4` becomes `v1.0.0`); major wins if both labels are present.

The labels are read from the pull request attached to the merge commit through the GitHub API (`commits/<sha>/pulls`); when no pull request, no label or the API call fails, the bump stays patch. When `HEAD` already carries a version tag the script reports `skip=true`, the tag step and goreleaser are skipped, and the run ends successfully: a repeated run for the same commit never creates a duplicate tag or release.

Conventional Commit prefixes are validated by the `commit-msg` hook and grouped in the release notes; `docs:` and `chore:` commits are left out of the notes.

## Artifacts

Every release publishes six archives plus checksums:

- `tofuops_<version>_<os>_<arch>.tar.gz` for `linux` and `darwin`,
- `tofuops_<version>_<os>_<arch>.zip` for `windows`,
- on `amd64` and `arm64` for each operating system,
- `SHA256SUMS` with the SHA-256 digest of every archive.

The archives carry `README.md`, `LICENSE` and the changelog. Every binary is built with `CGO_ENABLED=0`, so it runs without a C toolchain. The version, commit and build date come from the linker flags in `.goreleaser.yaml`:

```
-X github.com/Stone-IT-Cloud/tofuops/internal/cli.version={{.Version}}
-X github.com/Stone-IT-Cloud/tofuops/internal/cli.commit={{.Commit}}
-X github.com/Stone-IT-Cloud/tofuops/internal/cli.date={{.Date}}
```

## Verify a download

```bash
curl -LO https://github.com/Stone-IT-Cloud/tofuops/releases/download/v0.1.0/tofuops_0.1.0_darwin_arm64.tar.gz
curl -LO https://github.com/Stone-IT-Cloud/tofuops/releases/download/v0.1.0/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
tar -xzf tofuops_0.1.0_darwin_arm64.tar.gz
./tofuops version
```

The last command prints the version, the commit and the build date the release was built from.

## Manual release

Start the workflow by hand when you need a release without a new merge:

```bash
gh workflow run release.yml --ref main
```

The manual run uses the same script, so it bumps patch by default and skips when `HEAD` is already tagged.

## Prereleases and drafts

`release.github.prerelease: auto` marks a version with a suffix (for example `v0.2.0-rc.1`) as a prerelease, and `release.draft: false` publishes the release immediately. Release notes are grouped from the commit history; `CHANGELOG.md` is curated by hand for milestones and never rewritten by the workflow.

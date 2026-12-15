# Releasing

This guide explains how a merge to `main` becomes a tagged release with binaries for linux, macOS and Windows, what you must do to control the version bump, and how to verify a downloaded artifact.

## Every merge to main releases

`.github/workflows/release.yml` triggers on a completed `CI` run on `main`, and can also be started by hand with `workflow_dispatch`. It performs four steps:

1. Checks out `github.event.workflow_run.head_sha` with full history and tags. The run is bound to the commit whose CI passed, never to the moving tip of `main`, and it only runs for a successful `push` of this repository — a fork pull request that turns CI green never starts a release.
2. Computes the next version with `scripts/next-release-version.sh`.
3. Creates an annotated tag `vX.Y.Z` on that commit and pushes it with `scripts/publish-release-tag.sh`, which retries a rejected push, never reuses a tag that points at another commit, and force-moves the moving major tag (`v0`, `v1`, …) of the GitHub Action to the same commit.
4. Runs `goreleaser release --clean` (goreleaser v2) with `GITHUB_TOKEN`, which builds the artifacts and publishes the GitHub Release.

Each commit gets its own concurrency group (`release-<head_sha>`), so a pending release for one merge is never replaced by the release of another merge. Before tagging, the workflow reads the existing tag with `git rev-parse -q --verify "refs/tags/$NEXT_VERSION^{commit}"`: a tag that already points at this commit is a no-op, and a tag that points at a different commit fails the run loudly instead of publishing the wrong code.

## The version bump

The script reads the highest stable tag, defaults to `v0.0.0` when the repository has no stable tag yet, and derives the bump from the conventional commits since that tag:

- **major** when any commit carries `type!:` in its subject or a `BREAKING CHANGE:` footer (`v0.3.4` becomes `v1.0.0`),
- **minor** when any commit is a `feat` (`v0.3.4` becomes `v0.4.0`),
- **patch** for everything else — `fix`, `perf`, `docs`, `refactor`, `test`, `build`, `ci`, `chore`, `revert` (`v0.3.4` becomes `v0.3.5`).

Because the bump is derived from the commit subjects, Conventional Commits are a release contract and not a formatting preference: a feature committed as `chore:` ships as a patch. Two labels on the merged pull request override the derived bump when a human wants to force a version: `release:minor` (`v0.3.4` becomes `v0.4.0`) and `release:major` (`v0.3.4` becomes `v1.0.0`); major wins if both are present.

Only tags of the form `vX.Y.Z` are bump bases: a prerelease such as `v0.2.0-rc.1` never becomes the arithmetic base of a bump.

The labels are read from the pull request attached to the merge commit through the GitHub API (`commits/<sha>/pulls`); when no pull request, no label or the API call fails, the bump stays patch. When `HEAD` already carries a version tag the script asks GitHub whether that tag has a published release: when it does, the script reports `skip=true` and the tag step and goreleaser are skipped, so a repeated run for the same commit creates no duplicate tag or release; when a tag exists without a release (a publish step failed after tagging), the script reports that same version with `skip=false` so the artifacts are published on the retry.

Conventional Commit prefixes are validated by the `commit-msg` hook and grouped in the release notes; `docs:` and `chore:` commits are left out of the notes.

## Moving major tag for the GitHub Action

The published composite action (`action.yml`, see [the usage guide](../user/github-action.md)) is versioned by the same pipeline: after the release tag `vX.Y.Z` is pushed, `scripts/publish-release-tag.sh` derives the major tag (`v0.3.5` moves `v0`, `v1.0.0` moves `v1`) and force-pushes that annotated tag to the released commit. Consumers therefore choose between two pins:

- `Stone-IT-Cloud/tofuops@v1` follows the latest `v1.x.y` release of that major, because the pipeline moves the major tag on every stable release of the major;
- `Stone-IT-Cloud/tofuops@<40-hex commit SHA>` is immutable and never changes under the consumer.

A prerelease tag (`v0.2.0-rc.1`) moves no major tag. Two merges that finish CI concurrently can release out of order; the script only moves the major tag forward, so a release whose commit is behind the current major tag target leaves the major tag where the newer release put it.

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

## Branch cleanup

The repository sets `delete_branch_on_merge`, so GitHub deletes the head branch of a merged pull request as soon as the merge lands. Branches of forks are never deleted, because GitHub does not remove branches in someone else's repository. When a merged branch survives, delete it by hand:

```bash
git push origin --delete <branch>
```

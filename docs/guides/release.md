# Publish a release

Only the **Release** workflow in `lykart/alertforge` publishes packages.
Pushing a tag does not publish or deploy anything. The workflow must exist
on the default branch and at the selected tag. Protect `v*` tags against
unauthorized creation, updates and deletion. Allow the repository's
`GITHUB_TOKEN` to write releases and both GHCR packages. Check package
visibility separately before announcing public availability.

## Prepare

1. Complete the [release gates](../release-gates.md) for the reviewed
   commit. Check CI, including archive verification and both the current
   and preview database upgrade paths. Use the Kubernetes acceptance scope
   for the selected version. Review the workflow and scripts at the exact release commit.
2. From a clean checkout, run `task test:package` and optionally
   `task release:local VERSION=0.1.0-rc.1`. These use committed files in a
   disposable clone. The local release directory includes a native Linux
   container export and checksums. GoReleaser publishing is disabled.
3. Use a new, already pushed tag `vX.Y.Z` or `vX.Y.Z-rc.N` (N starts at 1).
   Confirm it points to the reviewed commit. Never reuse a published version.

## Publish explicitly

The following command **publishes**. Replace the example tag in both places:

```sh
gh workflow run release.yml --repo lykart/alertforge \
  --ref v0.1.0-rc.1 -f confirm=v0.1.0-rc.1
```

Read-only jobs verify the tag and test the containers on native Linux amd64
and arm64 runners. The amd64 job also packages the CLI archives. The publishing
job verifies checksums, revision labels and unused tags, pushes both images
with `-amd64` and `-arm64` suffixes and pulls each by digest. It publishes
the verified index as `ghcr.io/lykart/alertforge:0.1.0-rc.1`, checking both
platform descriptors. It packages a chart with the same version and appVersion, pins the index
by digest with `IfNotPresent`, and checks the rendered manifest. The
chart goes to `oci://ghcr.io/lykart/charts/alertforge` without the leading
`v` in its version. The workflow pulls it by digest and compares its bytes
before creating the GitHub Release. RCs are prereleases, never Latest.
The source chart bundled with CLI archives keeps its local defaults.

## Verify and recover

Download all release assets into an empty directory and verify them:

```sh
gh release download v0.1.0-rc.1 --repo lykart/alertforge
sha256sum -c checksums.txt
cat digests.txt
```

Compare the commit, index, platform and chart digests with the workflow summary.
Use the full `@sha256:…` references with `docker pull` and `helm pull` from
the intended consumer account. The chart archive checksum differs from its
OCI manifest digest. CLI archives cover Linux amd64/arm64 and macOS arm64;
the published container supports Linux amd64 and arm64.

Registry writes and GitHub Releases are not atomic. After a failure inspect
the run logs, GHCR tags and any draft before retrying. If a package was
published, preserve the evidence and use a new version. If nothing was
written, start a fresh dispatch so both jobs use the same artifact attempt.

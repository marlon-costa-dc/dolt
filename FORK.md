# marlon-costa-dc/dolt

A release-only fork of [DoltHub/dolt](https://github.com/DoltHub/dolt). It carries **no source
delta**: every commit here is an upstream release commit plus the release workflow in
`.github/workflows/dc-release.yml` and this file.

## Why it exists

The host tool registry pins Dolt to an exact release and verifies a GitHub artifact
attestation before installing it. Upstream releases carry a 24-hour `minimum_release_age`
cooldown because the bytes come from a third party. Re-publishing an upstream release from
this fork gives the pin our own attestation and `minimum_release_age: 0s`, so a release that
upstream published minutes ago can be installed on the same day without weakening the
cooldown that protects every other third-party tool.

## What the binary reports, and why it must stay a final version

`go/cmd/dolt/doltversion/version.go` keeps the **final upstream version** (`2.7.8`). The
`dc` identity lives in the release tag (`v2.7.8-dc.1`), in this repository and in the
attestation.

That is a contract, not a convention: Gas City validates the installed Dolt with
`internal/doltversion.CheckFinalMinimum`, which returns `ErrPreRelease` for any version
carrying a `-suffix` and reports it as a doctor error ("final release 2.6.0 or newer is
required for managed config"). A binary that printed `2.7.8-dc.1` would fail every managed
city it runs in.

## How a release is cut

1. `git fetch origin tag vX.Y.Z && git checkout -B dc-use vX.Y.Z`
2. Confirm `go/cmd/dolt/doltversion/version.go` still says `X.Y.Z` (no suffix).
3. Tag `vX.Y.Z-dc.N` and push it. The workflow cross-builds every tuple with upstream's own
   `go/utils/publishrelease/buildindocker.sh` (static ICU, `icu_static,timetzdata`), records
   `checksums.txt`, attests every asset with `actions/attest-build-provenance`, and publishes
   the release as a pre-release.

The workflow refuses to publish when the reported version carries a suffix or when the tag
does not name that version, so the failure is a build failure, never a binary that lies.

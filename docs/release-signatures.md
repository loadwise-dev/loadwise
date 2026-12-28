---
title: "Release signatures"
description: "Verify the Sigstore bundle attached to a Loadwise release."
---

Releases of Loadwise carry a Sigstore attestation bundle named `loadwise-<version>.sigstore.json`. Verify a download with the [GitHub CLI](https://cli.github.com/) 2.67.0 or later; earlier versions can exit with status 0 when no attestation matches the predicate type. Download the bundle from the release page, or with `gh release download <tag> --repo loadwise-dev/loadwise --pattern '*.sigstore.json'`.

A signature names the repository that produced it, and the repository moved from `IbrahimHafez1/loadwise` to `loadwise-dev/loadwise` after 0.10.0. Pass `-R IbrahimHafez1/loadwise` for releases up to and including 0.10.0, and `-R loadwise-dev/loadwise` for later releases. The predicate type URL below identifies the signature format and stays the same for every release.

## Releases published with signing

From 0.9.0, the release workflow built the editor packages (`loadwise-<version>-<platform>-<arch>.vsix`), and the bundle holds SLSA build provenance for them. For 0.9.0 and 0.10.0:

```sh
gh attestation verify loadwise-<version>-linux-x64.vsix --bundle loadwise-<version>.sigstore.json -R IbrahimHafez1/loadwise
```

For releases after 0.10.0:

```sh
gh attestation verify loadwise-<version>-linux-x64.vsix --bundle loadwise-<version>.sigstore.json -R loadwise-dev/loadwise
```

The current tag workflow also attaches `loadwise-<version>.intoto.jsonl`. Older signed releases can have just the bundle. The `.intoto.jsonl` file holds the same signed provenance as the bundle's DSSE envelope, one per line, in the layout SLSA tooling and OpenSSF Scorecard look for. Verify with the `.sigstore.json` bundle because the `.intoto.jsonl` file omits the certificate and transparency log entry needed to check the signature.

From 0.13.0 the scan engine is published as six `@loadwise/engine-<platform>-<arch>` packages, also with npm provenance, and `loadwise` records the SHA-256 of each binary.

The bundle does not cover the npm package of these releases. The workflow publishes it with npm provenance instead, so check it in a project that installed it:

```sh
npm audit signatures
```

## Releases signed afterwards

Releases 0.6.0 to 0.8.0 were published before signing existed and were signed later by the **sign published release** workflow. That signature is weaker and says something different. It does not say the workflow built the files. It says the files were already public and matched the digest GitHub recorded for the asset, or the integrity the npm registry reports for that version, when the workflow ran. The predicate also records the tag and the commit it pointed to. Releases before 0.6.0 have no bundle.

Pass its predicate type, so a build-provenance bundle is not accepted in its place. These releases were signed before the move, so they use `-R IbrahimHafez1/loadwise`:

```sh
gh attestation verify loadwise-<version>-linux-x64.vsix --bundle loadwise-<version>.sigstore.json \
  -R IbrahimHafez1/loadwise \
  --predicate-type https://github.com/IbrahimHafez1/loadwise/blob/main/docs/release-signatures.md#v1
```

For the npm package, fetch the tarball first and verify that file:

```sh
npm pack loadwise@<version>
gh attestation verify loadwise-<version>.tgz --bundle loadwise-<version>.sigstore.json \
  -R IbrahimHafez1/loadwise \
  --predicate-type https://github.com/IbrahimHafez1/loadwise/blob/main/docs/release-signatures.md#v1
```

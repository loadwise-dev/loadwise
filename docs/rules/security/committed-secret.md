---
id: committed-secret
title: committed-secret
description: "A tracked file contains a value that appears to be a credential."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A tracked file holds a credential: a non-placeholder value for a secret-looking key in a tracked `.env` file, or a high-confidence token format (AWS, GitHub, Slack, Stripe live, Google API key, private key block) in any tracked text file. Ignored `.env` files are never read, and the message shows only the key and a four-character prefix.

Tracked environment templates such as `.env.example` also report high-entropy credentials under secret-looking keys and in connection URLs. Placeholders, secret-manager references, short sample values and local default connection strings remain clean in templates.

A Google API key is contextual when a public-prefixed Firebase configuration variable such as `VITE_APP_FIREBASE_CONFIG` in a non-template env file contains JSON with a matching project ID, web app ID, and Firebase auth domain. Verify that the key is restricted to Firebase services. Other keys on the same line and keys in arbitrary source or JSON files retain their ordinary severity.

A value in a known provider token format that is not a placeholder (except a Twilio API key SID, an identifier that is reported but never confirmed), and a private key block whose body parses as a key holding private key material (a PKCS#1, PKCS#8, SEC1 or DSA key the platform key parser accepts, a whole encrypted key structure, an OpenSSH key with at least one key and a private section, or an OpenPGP block with a secret key packet) and whose binding name (`privateKey` in `{ stakeholder: 0, privateKey: "…`) has no placeholder word, are marked `confidence: "confirmed"` and stay in default output when they are outside example, demo, sample, test and fixture paths (such as `examples/`, `docker-examples/` or `config.example.json`). Paths are taken from the repository root, or from the scanned folder outside a repository, and a folder or file name counts only as a whole segment between `.`, `-` or `_` (so `docker-examples/` and `user.example.ts` count, `resample.ts` does not). A value found only because its env key looks secret is not confirmed.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "committed-secret": "off" }
}
```

---
id: weak-password-hash
title: weak-password-hash
description: "A password is hashed with an algorithm unsuitable for password storage."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

`createHash` with md5, sha1, sha256 or sha512 (or the crypto-js or md5 package) hashes a password or the digest is stored as one.

It also flags a password hashing function whose work factors are spelled out below the [OWASP Password Storage Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html) minimums:

- `argon2` and `@node-rs/argon2` (`hash`, `hashSync`, `hashRaw`, `hashRawSync`): the `argon2d` variant, or a `memoryCost` too small for its `timeCost`. OWASP lists equivalent settings, so the memory needed falls as passes rise: 47104 KiB at `timeCost` 1, 19456 at 2, 12288 at 3, 9216 at 4 and 7168 at 5 or more. An option left out takes the library default.
- `crypto.pbkdf2` and `pbkdf2Sync`: fewer than 1,300,000 iterations with sha1, 600,000 with sha256 or 210,000 with sha512.
- `crypto.scrypt` and `scryptSync`: an `N` (or `cost`) below 2^15 (32768). Node's default 32 MiB `maxmem` only fits N up to 16384 at block size 8, so a higher N also needs `maxmem` raised above 128 × N × block size.

Only literal values, constants (also through a shorthand option such as `{ memoryCost }`) and simple arithmetic such as `2 ** 16` count; values from configuration stay quiet, as do calls under a `NODE_ENV === 'test'` branch. PBKDF2 and scrypt also derive encryption keys, so they are judged only when the first argument is named like a password.

Not covered: Web Crypto `subtle.deriveBits` with PBKDF2 and the crypto-js `PBKDF2` helper (their key-derivation use is hard to tell apart from password storage), and scrypt's block size and parallelization.

By default only one proven form shows: an MD5 or SHA-1 digest of a value named like a password, also through a one-line project helper. A cache key, a password from `process.env`, a breach lookup, and a function that also uses bcrypt, argon2, scrypt or PBKDF2 (an upgrade from old hashes) are not proven. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. A password is hashed with MD5 or SHA-1, which an attacker who reads the hashes can compute billions of times a second. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `argon2`, `bcrypt` or `crypto.scrypt`. For a parameter finding, raise the work factor to the minimum or above, and use argon2id rather than argon2d.

## Configuration

The parameter minimums are configurable:

- `minArgon2MemoryCost`: the memory in KiB required at `timeCost` 2, default 19456. The other time costs scale by the same factor.
- `minPbkdf2Iterations`: the iterations required with sha256, default 600000. sha1 and sha512 scale by the same factor.
- `minScryptCost`: the smallest `N`, default 32768.

```json
{
  "rules": {
    "weak-password-hash": { "level": "error", "options": { "minArgon2MemoryCost": 65536 } }
  }
}
```

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "weak-password-hash": "off" }
}
```

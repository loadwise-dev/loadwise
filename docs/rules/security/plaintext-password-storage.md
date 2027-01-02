---
id: plaintext-password-storage
title: plaintext-password-storage
description: "A password is stored or written without being hashed."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A request password is written by an ORM create, update or save, or a raw INSERT or UPDATE, without being hashed. A value named like a hash or digest, and a model hook that hashes on save, keep it quiet.

By default only a finding marked `confidence: "confirmed"` shows: the request value reaches the database through something that runs no model hooks. That is the MongoDB driver (`db.collection("users").insertOne`), a Kysely or Drizzle query, directly or through a project method that hands its argument to one, a Prisma client in a project with no `$extends` or `$use`, or a raw SQL write. Code that can hash the value on the way withholds the confirmation: an assignment from a call, a hashing middleware, schema or DTO decorator, or a database function such as `crypt()`. So does a row with host or port columns, whose password has to be read back. A finding with other context, such as test code or a script, stays hidden. The rest of this rule's findings are hidden by default too: they appear with `--all-findings` and in `loadwise agent triage --include-review-first`. Set the rule to `"warn"` or `"error"` under `rules` in the Loadwise config to show all of them. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. A request value is written to a password column through a database driver or query builder that runs no model hooks, with no hashing on the way. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Hash it with `argon2`, `bcrypt` or `crypto.scrypt` first.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "plaintext-password-storage": "off" }
}
```

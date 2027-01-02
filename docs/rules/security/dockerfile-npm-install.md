---
id: dockerfile-npm-install
title: dockerfile-npm-install
description: "A Dockerfile runs `npm install` after copying the lockfile, so the image can resolve versions the lockfile does not pin."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

A `RUN npm install` or `RUN npm i` (shell form, exec form, or a line of a `RUN <<EOF` heredoc), with only flags, redirections (`> /dev/null`, `2>&1`) and an optional shell comment after it (options that take a separate value, such as `--registry <url>`, `--omit dev` or `--tag next`, count as flags), npm options allowed before the subcommand (`npm --prefix /app install`), optionally after `NAME=value` assignments (quoted values may contain spaces), an `if`, `while`, `until`, `then`, `do` or `else` keyword, a `!` negation, or inside `sh -c "..."` (also `bash`, `dash`, `ash` and `zsh`, and combined flags such as `bash -lc`), in a stage that has already copied `package-lock.json` or `npm-shrinkwrap.json` by name (or builds `FROM` an earlier stage that did), or that bind-mounts the lockfile into the same `RUN`. The `package*.json` glob counts only when a `package-lock.json` sits beside the Dockerfile (the glob does not match `npm-shrinkwrap.json`). When `package.json` and the lockfile disagree, `npm install` resolves other versions and rewrites the lockfile instead of failing. `npm ci` installs exactly the locked tree and is usually faster in a clean image.

Not flagged: text that is only printed or quoted (`echo "cd app && npm install"`), `npm ci`, installing named packages (`npm install -g pnpm`), `npm install --no-package-lock`, `--package-lock=false` or `--package-lock-only` (before or after the subcommand), a stage that copied only `package.json`, the `package*.json` glob with no lockfile beside the Dockerfile, and `COPY . .` (the rule cannot tell whether the build context has a lockfile). The build context is set outside the Dockerfile (`docker build <dir>`, a compose `context:`), so the glob is judged against the Dockerfile's own folder. Yarn and pnpm installs are not checked.

```dockerfile
COPY package.json package-lock.json ./
RUN npm ci --omit=dev
```

By default only one proven form shows: `npm install` in the same folder the package lockfile was copied or mounted to. A path that names local work, tests, benchmarks, demos or examples is left out. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. This runs npm install in a folder that has the package lockfile, and npm install can resolve other versions instead of failing. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-npm-install": "off" }
}
```

---
id: package-script-remote-code
title: package-script-remote-code
description: "A package.json install lifecycle script downloads code and runs it, for example `curl ... | sh`."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A `package.json` install lifecycle script (`preinstall`, `install`, `postinstall`, `preprepare`, `prepare`, `postprepare`), or a script it starts with `npm run`, `pnpm`, `yarn` or `bun run`, that downloads code and runs it in the same step: `curl ... | sh`, `wget -qO- ... | sudo bash`, `curl ... |& bash`, `curl ... | tee setup.sh | sh`, `iwr ... | iex`, `node -e "$(curl ...)"`, `eval "$(curl ...)"` and `bash <(curl ...)`. The code runs on every machine that installs the project, with no checksum or pinned version, so whoever controls the URL or the network path controls those machines. [npm docs: scripts](https://docs.npmjs.com/cli/using-npm/scripts)

Not reported: downloads saved to a file (`curl -o`, `-O`, a `>` redirect, or `wget` without `-O-`), data piped into a script file (`curl ... | node print.js`) or an archive tool, commands that only `echo` or `printf` the text, unless their output is piped or redirected, and scripts that do not run on install.

```json
"postinstall": "node scripts/install-binary.js"
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "package-script-remote-code": "off" }
}
```

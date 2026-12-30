# Try the packaged examples

Run these commands in a new disposable directory. The fixtures are scanned as source, so you can leave your project's files and services alone.

```sh
npm init -y
npm install --save-dev loadwise
node -e "const fs = require('node:fs'); fs.mkdirSync('loadwise-demo'); fs.cpSync('node_modules/loadwise/examples', 'loadwise-demo', { recursive: true })"
```

If Loadwise is already installed in your disposable project, start with the copy command. After installation, the scans work offline. Commands that show a finding that can fail a run exit with code 1. The clean controls exit with code 0. Several rules used here are [hidden by default](https://loadwise.mintlify.app/false-positives#rules-hidden-by-default), so those commands add `--all-findings`, and hidden findings do not change the exit code.

## Performance

```sh
npx loadwise perf loadwise-demo/slow.ts --all-findings
npx loadwise perf loadwise-demo/indexed.ts --all-findings
```

The first scan reports three findings. `array-repeated-membership` flags the repeated search through allowed IDs, `array-repeated-find` flags the repeated customer lookup and `reduce-copy-accumulator` flags copying the growing list of names. The control uses a `Set` for membership, a `Map` for customer lookups and appends each visible name to one output array.

The indexed example uses `forEach` so it skips empty order slots just as `filter` does. Both examples assume a dense array of customers.

## Recorded traces and query plans

These commands read local JSON files. They need no database connection.

```sh
npx loadwise perf traces loadwise-demo/repeated-db.otlp.json
npx loadwise perf traces loadwise-demo/repeated-db.otlp.json --threshold 6
npx loadwise perf plan loadwise-demo/postgres-plan.json
npx loadwise perf plan loadwise-demo/mongo-plan.json
```

The trace has five similar MongoDB calls. The default threshold reports `repeated-db-span`. Raising it to six leaves the same trace clean. The saved plans report `pg-sequential-scan` and `mongo-collection-scan`, respectively.

## Reliability, maintainability, security, and accessibility

```sh
npx loadwise check loadwise-demo/findings --only rel,maint,sec,a11y --all-findings
npx loadwise check loadwise-demo/clean --only rel,maint,sec,a11y --all-findings
```

| Checker         | Finding                         | Clean control                              |
| --------------- | ------------------------------- | ------------------------------------------ |
| Reliability     | `throw-non-error`               | Throws a `RangeError` instead of a string. |
| Maintainability | `ts-suppression-without-reason` | Uses a number and removes the suppression. |
| Security        | `insecure-random-for-secret`    | Uses `crypto.randomUUID()` for the token.  |
| Accessibility   | `a11y-img-missing-alt`          | Gives the image descriptive alt text.      |

The accessibility input is plain HTML. The scan examines the image tag without fetching its `src`. Security dependency advisory checks are outside this offline example.

## Python

```sh
npx loadwise perf polyglot loadwise-demo/labels.py --all-findings
npx loadwise perf polyglot loadwise-demo/labels-clean.py --all-findings
```

The first scan reports `python-copy-growing-list` because it rebuilds the list on every iteration. The control appends each label in place. This scan needs Loadwise's optional ast-grep dependency (`@ast-grep/cli-<platform>`), which npm installs by default on supported platforms.

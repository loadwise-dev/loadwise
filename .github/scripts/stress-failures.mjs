import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// Node's spec reporter ends a failed run with a "failing tests:" list: a `test at <file>:<line>:<column>` line, then the
// test name and its duration. The stress workflow turns those lists into one Markdown line per failing test.
const ansiEscape = new RegExp(String.raw`\u001b\[[\d;]*m`, 'g');
const location = /^test at (.+?):\d+:\d+$/;
const failedName = /^✖ (.+?) \([\d.]+ms\)$/;

/** Returns `file › name` for each test in the failing-tests list of one run's output. */
export function failingTests(output) {
  const lines = output.replaceAll(ansiEscape, '').split(/\r?\n/);
  const start = lines.findIndex((line) => line.trimEnd().endsWith('failing tests:'));
  if (start === -1) return [];
  const failures = [];
  for (let index = start + 1; index < lines.length - 1; index++) {
    const file = location.exec(lines[index].trim())?.[1];
    const name = file && failedName.exec(lines[index + 1].trim())?.[1];
    if (name) failures.push(`${file.replaceAll('\\', '/')} › ${name}`);
  }
  return failures;
}

/** One Markdown bullet per failing test, with how many of the repeated runs it failed in. */
export function failureSummary(outputs) {
  const counts = new Map();
  for (const output of outputs) {
    for (const failure of new Set(failingTests(output))) counts.set(failure, (counts.get(failure) ?? 0) + 1);
  }
  return [...counts].map(([failure, count]) => {
    // Use a longer Markdown delimiter than any run inside the test name or filename.
    const longestRun = (failure.match(/`+/g) ?? []).reduce((longest, run) => Math.max(longest, run.length), 0);
    const delimiter = '`'.repeat(longestRun + 1);
    const text = delimiter.length > 1 ? ` ${failure} ` : failure;
    return `- ${delimiter}${text}${delimiter} (failed in ${count} of ${outputs.length} runs)`;
  });
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const outputs = process.argv.slice(2).map((file) => fs.readFileSync(file, 'utf8'));
  const summary = failureSummary(outputs);
  if (summary.length) console.log(summary.join('\n'));
}

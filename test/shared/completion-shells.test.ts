import assert from 'node:assert/strict';
import test from 'node:test';
import { bashCompletion, fishCompletion, zshCompletion } from '../../lib/shared/completion-shells.js';
import type { CompletionModel } from '../../lib/shared/types/completion.js';

const model: CompletionModel = {
  commands: ['check', 'fix', 'explain'],
  checkers: ['perf', 'performance', 'rel', 'reliability'],
  crashFlag: '--report-crashes',
  scopes: {
    '': {
      options: ['--help', '--report-crashes', '--only'],
      paths: [],
      subcommands: ['check', 'fix', 'explain'],
      operands: 'directory',
      checkerOptions: ['--only'],
      positionalCheckers: false,
    },
    check: {
      options: ['--help', '--only', '--config'],
      paths: ['--config'],
      subcommands: [],
      operands: 'directory',
      checkerOptions: ['--only'],
      positionalCheckers: false,
    },
    'agent history': {
      options: ['--json'],
      paths: [],
      subcommands: [],
      operands: '',
      checkerOptions: [],
      positionalCheckers: true,
    },
  },
};

test('zsh and fish scripts carry every command, flag and checker the Bash script does', () => {
  const bash = bashCompletion(model);
  const bashWords = new Set(
    bash.match(/--[a-z][a-z0-9-]*|\b(?:check|fix|explain|perf|performance|rel|reliability)\b/g),
  );
  assert.ok(bashWords.size > 8);
  for (const [shell, script] of [
    ['zsh', zshCompletion(model)],
    ['fish', fishCompletion(model)],
  ] as const) {
    for (const word of bashWords) assert.ok(script.includes(word), `${shell} is missing ${word}`);
    assert.match(script, /agent history/, shell);
  }
});

test('zsh removes the option name and earlier list items from PREFIX before offering checker names', () => {
  const zsh = zshCompletion(model);
  assert.match(zsh, /compset -P '\*\[=,\]'\n\s+compadd -- "\$\{reply\[@\]\}"/);
  assert.doesNotMatch(zsh, /compadd -P/);
});

test('zsh and fish leave filenames like --name=value intact after the option separator', () => {
  assert.ok(zshCompletion(model).includes('if [[ "$end_of_options" == false && "$current" == --*=* ]]'));
  assert.ok(fishCompletion(model).includes("if test $end_of_options = false; and string match -q -r -- '^--[^=]+='"));
});

test('zsh avoids special parameters and registers with compdef; fish registers a completion function', () => {
  const zsh = zshCompletion(model);
  assert.doesNotMatch(zsh, /(?:^|\s)(?:options|path)=/);
  assert.match(zsh, /compdef _loadwise loadwise/);
  assert.match(zsh, /scope_options='--help --only --config'/);
  const fish = fishCompletion(model);
  assert.match(fish, /complete -c loadwise -f -a '\(__loadwise_complete\)'/);
  assert.match(fish, /case 'agent history'/);
});

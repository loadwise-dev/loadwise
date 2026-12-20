import path from 'node:path';
import fs from 'node:fs';
import { optionArguments, quoteArgument } from '../system/shell-argument.js';
import { hasWorkspaceDeclaration } from '../workspace-manifest.js';
import type { FixCommandValues } from '../types/source-report.js';

// Direct source checkers cannot combine their Git filters with --fix. Show a guarded unified
// command only when it can reproduce the original project and checker settings.
function changedFixCommand(command: string, project: string | undefined, values: FixCommandValues) {
  if (values.policy || values.schema || values.native || values.engine === 'native') return;
  let directory = project;
  if (project && !fs.statSync(project, { throwIfNoEntry: false })?.isDirectory()) {
    if (!['tsconfig.json', 'jsconfig.json'].includes(path.basename(project))) return;
    directory = path.dirname(project);
    // A directory scan can include workspace packages excluded by the explicit root config.
    if (hasWorkspaceDeclaration(directory)) return;
    // A directory scan can also include a companion config that an explicit file scan skips.
    const companion = path.basename(project) === 'jsconfig.json' ? 'tsconfig.json' : 'jsconfig.json';
    if (fs.existsSync(path.join(directory, companion))) return;
  }
  const args = ['npx', 'loadwise', 'fix', '--only', command];
  if (directory && directory !== '.') args.push(path.isAbsolute(directory) ? directory : './' + directory);
  if (values['loadwise-config']) args.push(...optionArguments('--config', values['loadwise-config']));
  for (const workspace of values.workspace) args.push(...optionArguments('--workspace', workspace));
  if (values.staged) args.push('--staged');
  else if (values['changed-since'] !== undefined)
    args.push(...optionArguments('--changed-since', values['changed-since']));
  return args.map(quoteArgument).join(' ');
}

// The same inputs make `--fix --only` rescan what was reported, so the ids it is given still match.
function fixAllCommand(
  command: string,
  project: string | undefined,
  files: readonly string[],
  values: FixCommandValues,
): string | undefined {
  if (values.readOnly) return;
  if (values.staged || values['changed-since'] !== undefined)
    return files.length ? undefined : changedFixCommand(command, project, values);
  const inputs: string[] = [];
  if (project !== undefined) inputs.push('-p', project);
  for (const name of values.workspace) inputs.push('--workspace', name);
  if (values.policy) inputs.push('--policy', values.policy);
  if (values['loadwise-config']) inputs.push('--loadwise-config', values['loadwise-config']);
  if (command === 'perf' || command === 'rel') {
    if (values.schema) inputs.push('--schema', values.schema);
    const engine = values.native ? 'native' : values.engine;
    if (values.with !== undefined && engine !== 'go') inputs.push('--engine', 'js');
    else if (engine) inputs.push('--engine', engine);
  } else if (command === 'a11y' && values.engine === 'go') inputs.push('--engine', 'go');
  inputs.push(...files.map((file) => (file.startsWith('-') ? './' + file : file)));
  return [`npx loadwise ${command}`, ...inputs.map(quoteArgument)].join(' ');
}

export { fixAllCommand };

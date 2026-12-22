// CircleCI checks for `.circleci/config.yml`: branch names and commit text that a `<< pipeline.* >>`
// value pastes into a run command or that the command hands to eval, orbs on a moving version, and
// Docker executor images without a version tag.
import { isSeq } from 'yaml';
import type { Scalar, YAMLMap } from 'yaml';
import type { FileFinding } from '../types/file-finding.js';
import {
  mapNode,
  mapValues,
  parseCiDocuments,
  reportMutableImage,
  reportShellInjections,
  sortFindings,
  stringNode,
} from './ci-shared.js';
import type { Report } from './ci-shared.js';
import { isCircleciFile } from '../../shared/config-file-names.js';

// Pipeline values are replaced in the config text before the job starts, so they become code.
const untrustedPipelineValue =
  /<<\s*(pipeline\.(?:git\.(?:branch|commit\.(?:subject|body|author\.(?:name|email)))|trigger_parameters\.(?:github_app|gitlab)\.(?:branch|commit_message|commit_title|commit_author_name|commit_author_email)))\s*>>/g;
// The branch name reaches the shell as an environment variable; only a second parse makes it code.
const untrustedVariable = /\$\{?(CIRCLE_BRANCH)(?!\w)/g;
const firstPartyNamespace = 'circleci';

// Run commands of every job and reusable command, including steps nested under `when:` or `unless:`.
function runCommands(root: YAMLMap): Scalar<string>[] {
  const pending = [...mapValues(root.get('jobs', true)), ...mapValues(root.get('commands', true))].map((owner) =>
    mapNode(owner)?.get('steps', true),
  );
  const commands: Scalar<string>[] = [];
  while (pending.length) {
    const steps = pending.pop();
    for (const item of isSeq(steps) ? steps.items : []) {
      const step = mapNode(item);
      if (!step) continue;
      const run = step.get('run', true);
      const command = stringNode(run) ?? stringNode(mapNode(run)?.get('command', true));
      if (command) commands.push(command);
      for (const condition of ['when', 'unless']) pending.push(mapNode(step.get(condition, true))?.get('steps', true));
    }
  }
  return commands;
}

function reportPipelineValues(command: Scalar<string>, text: string, report: Report): void {
  if (!command.range) return;
  // Pipeline values sit on one source line, so the raw scalar text keeps their positions.
  const [start, end] = command.range;
  for (const match of text.slice(start, end).matchAll(untrustedPipelineValue)) {
    report(
      'circleci-script-injection',
      start + match.index,
      `\`${match[0]}\` pastes ${match[1]}, text the commit or branch author controls, into the command before it runs, so the author can inject commands. Set it under \`environment:\` and read the variable instead.`,
    );
  }
}

function reportOrbs(node: unknown, report: Report): void {
  for (const value of mapValues(node)) {
    const orb = stringNode(value);
    if (!orb?.range) continue;
    const [name, version = ''] = orb.value.trim().split('@');
    const namespace = name.split('/')[0].toLowerCase();
    if (namespace === firstPartyNamespace || (version !== 'volatile' && !version.startsWith('dev:'))) continue;
    report(
      'circleci-unpinned-orb',
      orb.range[0],
      `Orb "${orb.value.trim()}" uses the moving version "${version}", so whoever publishes ${namespace} orbs can change the steps that run with this project's secrets. Pin a full released version such as @1.2.3.`,
    );
  }
}

function reportImages(root: YAMLMap, report: Report): void {
  for (const owner of [...mapValues(root.get('jobs', true)), ...mapValues(root.get('executors', true))]) {
    const docker = mapNode(owner)?.get('docker', true);
    for (const item of isSeq(docker) ? docker.items : [])
      reportMutableImage(mapNode(item)?.get('image', true), 'circleci-unpinned-image', 'Docker executor', report);
  }
}

function checkCircleci(file: string, text: string): FileFinding[] {
  if (!isCircleciFile(file)) return [];
  const parsed = parseCiDocuments(text);
  if (!parsed) return [];
  const { roots, report, findings } = parsed;
  for (const root of roots) {
    const commands = runCommands(root);
    for (const command of commands) reportPipelineValues(command, text, report);
    reportShellInjections(commands, text, untrustedVariable, 'circleci-script-injection', report);
    reportOrbs(root.get('orbs', true), report);
    reportImages(root, report);
  }
  return sortFindings(findings);
}

export { checkCircleci, isCircleciFile };

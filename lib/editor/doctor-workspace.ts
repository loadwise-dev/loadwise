import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import { registeredSignals, signalDirectory } from '../shared/agent/notify-editor.js';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { packageManifest } from '../shared/package-root.js';
import { isRecord } from '../shared/system/is-record.js';
import { parseJsonc } from '../shared/system/jsonc-tree.js';
import { editorServerVersion } from './setup-server.js';
import { configuredTaskCli } from './workspace-task.js';

const taskRepair = 'Review .vscode/tasks.json, then run loadwise editor setup --no-extension from the workspace root.';
const maxTaskBytes = 1024 * 1024;

function taskStatus(directory: string) {
  const folder = path.join(directory, '.vscode');
  const file = path.join(folder, 'tasks.json');
  try {
    if (fs.lstatSync(folder, { throwIfNoEntry: false })?.isSymbolicLink())
      return { status: 'unverified', reason: 'The .vscode folder is linked. Check the task in the editor.' };
    const stat = fs.lstatSync(file, { throwIfNoEntry: false });
    if (!stat) return { status: 'absent' };
    if (!stat.isFile() || stat.nlink !== 1)
      return { status: 'unverified', reason: 'Use a regular, unlinked .vscode/tasks.json for automatic setup.' };
    const source = readBoundedFixText(file, maxTaskBytes);
    if (source === undefined)
      return {
        status: 'unverified',
        reason: 'Check .vscode/tasks.json manually. Doctor reads UTF-8 files up to 1 MiB.',
      };
    const root = parseJsonc(source);
    if (root && root.members.filter((member) => member.name === 'tasks').length > 1)
      return { status: 'invalid', reason: 'Keep only one tasks array in .vscode/tasks.json.' };
    const config = root?.value;
    if (!isRecord(config) || (config.tasks !== undefined && !Array.isArray(config.tasks)))
      return { status: 'invalid', reason: 'Fix the JSONC object and tasks array in .vscode/tasks.json.' };
    const tasks = config.tasks?.filter((entry: unknown) => isRecord(entry) && entry.label === 'Loadwise: watch');
    if (!tasks?.length) return { status: 'absent' };
    if (tasks.length > 1)
      return { status: 'duplicate', reason: 'Keep only one Loadwise: watch task in .vscode/tasks.json.' };
    const cli = configuredTaskCli(directory, config.version, tasks[0]);
    if (!cli)
      return {
        status: 'unverified',
        watchTask: true,
        reason: `The watch task is customized or its CLI is unavailable. ${taskRepair}`,
      };
    const version = editorServerVersion(cli);
    if (version && semver.lt(version, packageManifest.version))
      return { status: 'outdated', version, reason: `The task uses an older per-user server. ${taskRepair}` };
    return { status: 'configured' };
  } catch {
    return { status: 'unverified', reason: `Could not read the workspace task. ${taskRepair}` };
  }
}

// Registration files can outlive an editor. An active probe would delete them and trigger a rescan.
function listenerStatus(directory: string, configured: boolean) {
  try {
    if (registeredSignals(signalDirectory(directory)).length)
      return {
        status: 'registered',
        reason: 'A refresh listener is registered for this folder. Liveness was not tested.',
      };
    const action = configured
      ? 'Start Loadwise: watch from Terminal > Run Task if you use task diagnostics.'
      : 'Open the project and a supported file in the editor, then check the Loadwise output.';
    return { status: 'inactive', reason: `No refresh listener found for this exact folder. ${action}` };
  } catch {
    return { status: 'unknown', reason: 'Check access to the temporary folder and restart the integration.' };
  }
}

export function doctorWorkspace(directory: string, extensionInstalled: boolean | undefined) {
  const task = taskStatus(directory);
  const configured = task.status === 'configured' || task.status === 'outdated';
  const watchTask = configured || task.status === 'duplicate' || task.watchTask;
  let conflict: string | undefined;
  if (watchTask && extensionInstalled === undefined)
    conflict =
      'Extension status unknown. Check the Extensions view or run loadwise editor doctor --editor <name> to check for duplicate diagnostics.';
  if (watchTask && extensionInstalled)
    conflict =
      'A Loadwise: watch task may run alongside the extension. If diagnostics repeat, stop the watch task or disable the extension for this workspace.';
  return { task, listener: listenerStatus(directory, configured), conflict };
}

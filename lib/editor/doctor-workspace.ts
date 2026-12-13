import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import * as ts from 'typescript';
import { registeredSignals, signalDirectory } from '../shared/agent/notify-editor.js';
import { packageManifest } from '../shared/package-root.js';
import { isRecord } from '../shared/system/is-record.js';
import { editorServerVersion } from './setup-server.js';
import { hasWorkspaceTask, workspaceTaskServer } from './workspace-task.js';

const taskRepair = 'Review .vscode/tasks.json, then run loadwise editor setup --no-extension from the workspace root.';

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
    const { config, error } = ts.parseConfigFileTextToJson('tasks.json', fs.readFileSync(file, 'utf8'));
    if (error || !isRecord(config) || (config.tasks !== undefined && !Array.isArray(config.tasks)))
      return { status: 'invalid', reason: 'Fix the JSONC object and tasks array in .vscode/tasks.json.' };
    const tasks = config.tasks?.filter((entry: unknown) => isRecord(entry) && entry.label === 'Loadwise: watch');
    if (!tasks?.length) return { status: 'absent' };
    if (tasks.length > 1)
      return { status: 'duplicate', reason: 'Keep only one Loadwise: watch task in .vscode/tasks.json.' };
    if (!hasWorkspaceTask(directory))
      return { status: 'unverified', reason: `The watch task is customized or its CLI is unavailable. ${taskRepair}` };
    const server = workspaceTaskServer(directory);
    const version = server && editorServerVersion(server);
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

export function doctorWorkspace(directory: string, extensionInstalled: boolean) {
  const task = taskStatus(directory);
  const configured = task.status === 'configured' || task.status === 'outdated';
  const conflict =
    configured && extensionInstalled
      ? 'Both a watch task and an extension are installed. If diagnostics repeat, stop the watch task or disable the extension for this workspace.'
      : undefined;
  return { task, listener: listenerStatus(directory, configured), conflict };
}

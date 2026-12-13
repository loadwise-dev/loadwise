import fs from 'node:fs';
import path from 'node:path';
import { listFiles } from '../maintainability/cli/inputs.js';
import { projectConfigFile } from './config.js';
import { isBuildOutputFolder } from './system/build-output.js';
import {
  coveringConfig,
  hasWorkspaceDeclaration,
  implementationSource,
  projectConfig,
  subdirectories,
} from './workspaces.js';
import type { WorkspaceFileInventory, WorkspacePackage } from './workspaces.js';

// Some multi-service repositories have no workspace manifest. Only search the immediate
// conventional app and service folders, and require a visible source in each candidate.
function conventionalProjectGroups(root: string): { parent: string; projects: WorkspacePackage[] }[] {
  if (projectConfig(root) || projectConfigFile(root)) return [];
  if (hasWorkspaceDeclaration(root) || coveringConfig(root)) return [];
  return ['apps', 'services'].flatMap((group) => {
    const parent = path.join(root, group);
    if (!fs.lstatSync(parent, { throwIfNoEntry: false })?.isDirectory()) return [];
    const projects = subdirectories(parent).flatMap((name) => {
      if (isBuildOutputFolder(parent, name)) return [];
      const directory = path.join(parent, name);
      const config = projectConfig(directory);
      return config && fs.lstatSync(config, { throwIfNoEntry: false })?.isFile()
        ? [{ directory, config, name: group + '/' + name }]
        : [];
    });
    return projects.length ? [{ parent, projects }] : [];
  });
}

function conventionalProjects(root: string, inventory: WorkspaceFileInventory = listFiles): WorkspacePackage[] {
  return conventionalProjectGroups(root).flatMap(({ parent, projects }) => {
    const visible = new Set(
      inventory(parent)
        .filter((file) => implementationSource.test(file))
        .map((file) => file.split('/')[0]),
    );
    return projects
      .filter(({ directory }) => visible.has(path.basename(directory)))
      .sort((left, right) => left.name.localeCompare(right.name));
  });
}

export { conventionalProjectGroups, conventionalProjects };

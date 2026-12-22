import fs from 'node:fs';
import path from 'node:path';
import { listFiles } from './system/project-files.js';
import { projectConfigFile } from './config.js';
import { isBuildOutputFolder } from './system/build-output.js';
import { relativePosix } from './system/posix-path.js';
import { hasWorkspaceDeclaration, implementationSource, projectConfig, subdirectories } from './workspaces.js';
import { coveringConfig } from './covering-config.js';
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

function groupedProjects(root: string, inventory: WorkspaceFileInventory): WorkspacePackage[] {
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

// Auto-discovery stops here so a repository of many small configs keeps a bounded scan.
const maximumNestedProjects = 32;

// Folders holding tests, samples, docs or third-party code, whose configs are not the repository's own projects.
const nonProjectFolder =
  /^(?:\..*|node_modules|__tests__|__mocks__|__fixtures__|__testfixtures__|tests?|specs?|e2e|[\w.-]+-(?:tests?|e2e)|fixtures?|examples?|samples?|docs?|documentation|vendors?|third[-_]party)$/i;

interface NestedProjects {
  projects: WorkspacePackage[];
  // Nested projects found beyond the cap, which stay unchecked.
  omitted: string[];
}

// The shallowest sub-folder with its own tsconfig.json or jsconfig.json above each visible source, outside the
// apps and services groups. Each source belongs to at most one such folder, so their scans never overlap.
function nestedProjects(root: string, inventory: WorkspaceFileInventory, grouped: readonly string[]): NestedProjects {
  const groupedFolders = grouped.map((directory) => relativePosix(root, directory));
  const kinds = new Map<string, 'project' | 'ignored' | 'plain'>();
  const folderKind = (folder: string) => {
    let kind = kinds.get(folder);
    if (kind) return kind;
    if (nonProjectFolder.test(path.posix.basename(folder)) || isBuildOutputFolder(root, folder)) kind = 'ignored';
    else {
      const config = projectConfig(path.join(root, folder));
      kind = config && fs.lstatSync(config, { throwIfNoEntry: false })?.isFile() ? 'project' : 'plain';
    }
    kinds.set(folder, kind);
    return kind;
  };
  const found = new Set<string>();
  for (const file of inventory(root, groupedFolders)) {
    if (!implementationSource.test(file)) continue;
    const segments = file.split('/').slice(0, -1);
    for (let depth = 1; depth <= segments.length; depth++) {
      const folder = segments.slice(0, depth).join('/');
      const kind = folderKind(folder);
      if (kind === 'plain') continue;
      if (kind === 'project') found.add(folder);
      break;
    }
  }
  // A folder whose config sits above a grouped app would scan that app twice.
  const folders = [...found]
    .filter((folder) => !groupedFolders.some((grouped) => grouped.startsWith(folder + '/')))
    .sort((left, right) => left.localeCompare(right));
  return {
    projects: folders.slice(0, maximumNestedProjects).flatMap((folder) => {
      const directory = path.join(root, folder);
      const config = projectConfig(directory);
      return config ? [{ directory, config, name: folder }] : [];
    }),
    omitted: folders.slice(maximumNestedProjects),
  };
}

// Projects inferred under a root with no config of its own: immediate apps and services folders, then the
// shallowest other sub-folders with their own config.
function inferredProjects(root: string, inventory: WorkspaceFileInventory = listFiles): NestedProjects {
  if (projectConfig(root) || projectConfigFile(root)) return { projects: [], omitted: [] };
  if (hasWorkspaceDeclaration(root) || coveringConfig(root)) return { projects: [], omitted: [] };
  const grouped = groupedProjects(root, inventory);
  const nested = nestedProjects(
    root,
    inventory,
    grouped.map(({ directory }) => directory),
  );
  return { projects: [...grouped, ...nested.projects], omitted: nested.omitted };
}

function conventionalProjects(root: string, inventory: WorkspaceFileInventory = listFiles): WorkspacePackage[] {
  return inferredProjects(root, inventory).projects;
}

export { conventionalProjectGroups, conventionalProjects, inferredProjects, maximumNestedProjects };

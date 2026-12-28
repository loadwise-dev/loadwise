// Which packages of a monorepo root a source check reads, and what it says about those it cannot.
import path from 'node:path';
import {
  type discoverWorkspaces,
  workspaceFileInventory,
  workspacePackageCoverage,
  type WorkspaceDirectory,
  type WorkspacePackage,
} from './workspaces.js';

interface Candidates {
  packages: readonly WorkspacePackage[];
  withoutConfig: readonly WorkspaceDirectory[];
  /** Whether a source of a package without a config is not already checked by the root config. */
  keepsSource(file: string): boolean;
}

function noteUncheckedWorkspaces(workspaces: readonly (WorkspaceDirectory & { container: boolean })[]): void {
  for (const { name, container } of workspaces) {
    const explanation = container
      ? 'it contains sources outside the outer workspace scan; skipped those sources. Check the nested workspace separately.'
      : "a sub-folder's own tsconfig.json or jsconfig.json holds some sources; skipped those sources. Add a tsconfig.json to the package to check them.";
    console.error(`Note: workspace ${name} has no tsconfig.json or jsconfig.json, and ${explanation}`);
  }
}

function chooseWorkspaces(
  directory: string,
  discovered: ReturnType<typeof discoverWorkspaces>,
  { packages, withoutConfig, keepsSource }: Candidates,
) {
  const inventory = workspaceFileInventory(directory, withoutConfig.length > 1);
  const selectedPackages: (WorkspacePackage | WorkspaceDirectory)[] = [...packages, ...withoutConfig];
  const selectedDirectories = [...discovered.packages, ...discovered.withoutConfig].map(({ directory }) => directory);
  const selected = selectedPackages.flatMap((workspace) => {
    if ('config' in workspace) return [workspace];
    const { configs, ...packageCoverage } = workspacePackageCoverage(
      workspace.directory,
      selectedDirectories,
      inventory,
    );
    const nestedProjects = configs.map((config) => ({
      name: `${workspace.name}/${path.basename(path.dirname(config))}`,
      directory: path.dirname(config),
      config,
    }));
    return [
      { ...workspace, ...packageCoverage, sources: packageCoverage.sources.filter(keepsSource) },
      ...nestedProjects,
    ];
  });
  const unchecked = selected.flatMap((workspace) =>
    'skippedSources' in workspace && workspace.skippedSources.length ? [workspace] : [],
  );
  const chosen = selected.filter((workspace) => 'config' in workspace || workspace.sources.length);
  return { inventory, unchecked, chosen };
}

export { chooseWorkspaces, noteUncheckedWorkspaces };

import type { LoadedFile, SiteFixInput } from '../../shared/types.js';
import type { FolderBoundary } from './module-graph.js';
import type { PreviewInputs } from './scan-report.js';

/** The file loader a fix builder receives, with what the scan attaches to it for the whole run. */
export interface ProjectLoad extends PreviewInputs {
  (filename: string): LoadedFile | null;
  /** The project root, once a fix run has set it. */
  projectRoot?: string;
  /** Folder rules that apply to imports introduced by a fix. */
  boundaries?: readonly FolderBoundary[];
  /** Modules other fixes of this run already create, so a new one is not given the same name. */
  createdModules?: Set<string>;
  /** Where this run reported `unused-import`, as `file:line:column`. */
  reportedUnusedImports?: Set<string>;
}

/** What a builder that needs the project root or the scan's index is called with. */
export type ProjectSiteFixInput = SiteFixInput & { load: ProjectLoad };

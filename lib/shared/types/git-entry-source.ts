/** Paths Git lists under a directory, relative to it; `links` holds the ones Git records as symbolic links. */
export interface GitEntries {
  entries: readonly string[];
  links: ReadonlySet<string>;
}

export type GitEntrySource = (directory: string) => GitEntries | undefined;

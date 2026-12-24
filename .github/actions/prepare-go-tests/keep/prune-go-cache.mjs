// Deletes the entries of GOCACHE that this job did not use, so that a saved cache holds one set of compiled packages.
// Without it every new cache key adds a set: the job starts from the previous cache and saves old and new together.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

// Go marks an entry as used by setting its modification time, but only when that is more than an hour old
// (mtimeInterval in cmd/go/internal/cache). An entry from the hour before the job may have been used without a mark.
const unmarkedUseMs = 60 * 60 * 1000;
const entryFolder = /^[0-9a-f]{2}$/;

/** Deletes whole entries only: Go marks a cached program on its folder, not on the file inside. */
export function pruneGoCache(cache, jobStartMs) {
  const counts = { kept: 0, deleted: 0 };
  for (const folder of fs.readdirSync(cache).filter((name) => entryFolder.test(name)))
    for (const name of fs.readdirSync(path.join(cache, folder))) {
      const entry = path.join(cache, folder, name);
      const used = fs.statSync(entry).mtimeMs >= jobStartMs - unmarkedUseMs;
      if (!used) fs.rmSync(entry, { recursive: true });
      counts[used ? 'kept' : 'deleted']++;
    }
  return counts;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const jobStartSeconds = Number(process.env.GO_CACHE_RESTORED_AT);
  if (!process.env.GOCACHE || !jobStartSeconds)
    throw new Error('GOCACHE and GO_CACHE_RESTORED_AT come from prepare-go-tests.');
  const { kept, deleted } = pruneGoCache(process.env.GOCACHE, jobStartSeconds * 1000);
  console.log(`Kept ${kept} entries of the Go cache and deleted ${deleted} that this job did not use.`);
}

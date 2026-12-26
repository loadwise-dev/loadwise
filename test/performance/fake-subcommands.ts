// Preloaded with --require: stands in for the db command module so dispatch is tested on its own. The
// hook sees both require() and import(), so it works however the CLI loads it.
import { registerHooks } from 'node:module';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const databaseCommand = pathToFileURL(path.resolve(import.meta.dirname, '../../lib/performance/db/cli.js')).href;

registerHooks({
  load(url, context, nextLoad) {
    if (url !== databaseCommand) return nextLoad(url, context);
    process.stderr.write('fake loaded: db\n');
    const source = `export async function run(argv) {
  console.log(JSON.stringify({ argv }));
  return 3;
}`;
    return { format: 'module', shortCircuit: true, source };
  },
});

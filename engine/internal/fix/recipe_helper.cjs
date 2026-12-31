'use strict';
// Runs a user's fix recipes for the engine: a .cjs module they named, so it needs Node. The engine checks every
// replacement a recipe returns. node_helper.cjs reads the requests.

let recipes;

function load({ file }) {
  const loaded = require(file);
  const isPlain =
    typeof loaded === 'object' && loaded !== null && [null, Object.prototype].includes(Object.getPrototypeOf(loaded));
  if (!isPlain) throw new Error('Export an object mapping checker/rule-id keys to fix recipe functions.');
  for (const [key, handler] of Object.entries(loaded)) {
    if (!/^(perf|rel|maint|sec|a11y)\/[a-z0-9]+(?:-[a-z0-9]+)*$/.test(key) || typeof handler !== 'function') {
      throw new Error(`Invalid fix recipe "${key}". Expected a checker/rule-id key and a function.`);
    }
  }
  recipes = loaded;
  return Object.keys(loaded);
}

const operations = { load, run: ({ key, finding, source }) => recipes[key]({ finding, source }) };

// A failure must end this process, which the engine notices.
void serve(operations);

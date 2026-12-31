'use strict';
// Runs the project's own Prettier for the engine, which is JavaScript and so needs Node. The engine decides which copy
// is loaded, which files it may touch and what is kept of its output; this only calls it. node_helper.cjs reads the
// requests.

const loaded = new Map();
const configs = new Map();

function rangeOffsets(text, startRow, endRow) {
  const starts = [0];
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1)) starts.push(index + 1);
  const rangeEnd = endRow < starts.length ? starts[endRow] - 1 : text.length;
  return { rangeStart: starts[Math.min(startRow, starts.length - 1)], rangeEnd };
}

const operations = {
  resolve: ({ entry }) => require.resolve(entry),
  load({ entry }) {
    const prettier = require(entry);
    loaded.set(entry, prettier);
    return {
      version: typeof prettier.version === 'string' ? prettier.version : null,
      locatesConfig: typeof prettier.resolveConfigFile === 'function',
    };
  },
  configFile: ({ entry, file }) => loaded.get(entry).resolveConfigFile(file),
  async accepts({ entry, file, ignorePath, resolveConfig }) {
    const info = await loaded.get(entry).getFileInfo(file, { ignorePath, resolveConfig });
    return !info.ignored && Boolean(info.inferredParser);
  },
  async config({ entry, file, editorconfig }) {
    configs.set(file, (await loaded.get(entry).resolveConfig(file, { editorconfig })) ?? {});
  },
  async format({ entry, file, text, startRow, endRow }) {
    const range = rangeOffsets(text, startRow, endRow);
    // `auto` keeps the file's own line endings on the rows Prettier leaves alone.
    const options = { ...configs.get(file), filepath: file, ...range, endOfLine: 'auto' };
    return { text: await loaded.get(entry).format(text, options), ...range };
  },
};

// A failure must end this process, which the engine notices.
void serve(operations);

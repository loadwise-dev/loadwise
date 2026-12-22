// Records every attachSiteFixes call a test makes: the findings before, the project's files and the findings after.
const modules = {
  'lib/performance/site-fix.js': 'source',
  'lib/maintainability/cli/site-fix.js': 'maint',
};

export function transformFixes(relativePath, source) {
  const tool = modules[relativePath];
  if (!tool) return source;
  const declaration = 'function attachSiteFixes(';
  if (!source.includes(declaration)) throw Error('attachSiteFixes signature drift in ' + relativePath);
  return source.replace(
    declaration,
    `function attachSiteFixes(...args) {
    return globalThis.__captureFixes('${tool}', originalAttachSiteFixes, args);
  }
  function originalAttachSiteFixes(`,
  );
}

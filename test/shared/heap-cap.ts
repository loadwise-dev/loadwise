// The test runner caps every test process through NODE_OPTIONS (scripts/run-tests.ts), which stops the in-process
// checkers re-spawning with a larger heap. A test of the re-spawn path removes that flag from its child's environment.
export function withoutHeapCap(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const nodeOptions = (env.NODE_OPTIONS ?? '')
    .replaceAll(/(^|\s)--max[-_]old[-_]space[-_]size(=\S*|\s+\S+)?/g, ' ')
    .trim();
  const { NODE_OPTIONS: _capped, ...rest } = env;
  return nodeOptions ? { ...rest, NODE_OPTIONS: nodeOptions } : rest;
}

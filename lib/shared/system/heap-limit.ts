// Node's default old-space limit is about 4 GB, which a scan of a large monorepo can exceed.
// A command that scans in this process gets a larger limit derived from the machine unless the user already chose one.

const heapFlagName = '--max-old-space-size';
// Node accepts the underscore spelling of V8 flags too.
const heapFlagPattern = /^--max[-_]old[-_]space[-_]size(?:[-_]percentage)?(?:=(\+?\d+(?:\.\d+)?))?$/;

function heapFlags(args: readonly string[]): string[] {
  const flags: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const flag = heapFlagPattern.exec(args[i]);
    if (!flag) continue;
    if (flag[1]) flags.push(args[i]);
    else if (/^\+?\d+(?:\.\d+)?$/.test(args[i + 1])) {
      flags.push(`${heapFlagName}=${args[i + 1]}`);
      i++;
    }
  }
  return flags;
}

function environmentHeapFlags(nodeOptions: string | undefined): string[] {
  return heapFlags((nodeOptions ?? '').replaceAll('"', '').split(/\s+/));
}

function userSetHeapLimit(nodeOptions = process.env.NODE_OPTIONS, execArgv = process.execArgv) {
  return heapFlags(execArgv).length > 0 || environmentHeapFlags(nodeOptions).length > 0;
}

export { userSetHeapLimit };

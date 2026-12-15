import { realTarget } from '../system/real-target.js';
import { terminalSafe } from '../system/terminal-safe.js';
import { readReversalReceipt, withReversalReceiptLock } from './fix-history.js';
import { renderFixPatch } from './fix-patch.js';
import { reverseTarget } from './fix-reversal-proof.js';
import { writeFixUpdates } from './project-file-access.js';
import { relativePosix } from '../system/posix-path.js';

interface ReverseFixOptions {
  directory: string;
  runId: string;
  apply: boolean;
  json: boolean;
}

function executeReverse(root: string, { runId, apply, json }: ReverseFixOptions): number {
  const receipt = readReversalReceipt(root, runId);
  const recovering = receipt.state === 'applying' || receipt.state === 'reversing';
  const updates = reverseTarget(root, receipt.proof, recovering);
  const files = updates.map(({ file, after }) => ({
    file: relativePosix(root, file),
    action: after === undefined ? 'remove' : 'restore',
  }));
  if (apply) {
    receipt.setState('reversing');
    writeFixUpdates(
      updates,
      () => receipt.setState('reversed'),
      undefined,
      () => receipt.setState(receipt.state ?? 'applied'),
    );
  }
  const patch = apply ? undefined : renderFixPatch(updates, root).toString('utf8');
  if (json) console.log(JSON.stringify({ runId, dryRun: !apply, files, ...(patch !== undefined && { patch }) }));
  else if (apply) console.log(`Reversed fix run ${runId} in ${files.length} file(s).`);
  else {
    console.log(`Reversal preview for fix run ${runId}. Review the patch, then rerun with --apply to reverse it.\n`);
    if (patch) process.stdout.write(terminalSafe(patch));
  }
  return 0;
}

function runReverse(options: ReverseFixOptions): number {
  const root = realTarget(options.directory);
  const run = () => executeReverse(root, options);
  return options.apply ? withReversalReceiptLock(root, options.runId, run) : run();
}

export { runReverse };

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from './helpers.js';

const mongooseFiles = {
  'node_modules/mongoose/index.d.ts': `
    export interface Query<T> extends PromiseLike<T> { session(value: unknown): Query<T>; lean(): Query<T> }
    export class Model<T> {
      static findById(id: string): Query<{ balance: number; name: string; save(options?: object): Promise<unknown> }>;
      static updateOne(filter: object, update: object, options?: object): Promise<unknown>;
      save(options?: object): Promise<this>;
    }`,
  'models.ts': `
    import { Model } from 'mongoose';
    export class Account extends Model<unknown> { balance!: number; name!: string; }`,
};

function findingsFor(source: string, ruleId: string, files = {}) {
  return lint(source, files).filter((finding) => finding.ruleId === ruleId);
}

// These tables are built from SyntaxKind members whose numbers differ between the bundled and native
// compilers; the rules must read them for whichever compiler parsed the file.
test('check-then-update-race sees compound and plain arithmetic on a read document', () => {
  const source = `import { Account } from './models';
export async function withdraw(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save();
}
export async function deposit(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance = account.balance + amount;
  await account.save();
}`;
  assert.deepEqual(
    findingsFor(source, 'check-then-update-race', mongooseFiles).map((finding) => finding.line),
    [5, 10],
  );
});

test('loop-copy-accumulator treats counting loops over small literals as bounded in either direction', () => {
  const ascending = `export function build() {
  let list: number[] = [];
  for (let i = 0; i < 5; i++) list = [...list, i];
  return list;
}`;
  const descending = ascending.replace('let i = 0; i < 5; i++', 'let i = 5; i >= 0; i--');
  const unbounded = ascending.replace('i < 5', 'i < size').replace('build()', 'build(size: number)');
  for (const source of [ascending, descending]) {
    const [finding] = findingsFor(source, 'loop-copy-accumulator');
    assert.match(finding.contextualReason ?? '', /small fixed set/);
  }
  assert.equal(findingsFor(unbounded, 'loop-copy-accumulator')[0].contextualReason, undefined);
});

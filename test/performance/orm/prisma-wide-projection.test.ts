import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'prisma-wide-projection';
const methods =
  'findUnique(args?: object): Promise<any>; findUniqueOrThrow(args?: object): Promise<any>; findFirst(args?: object): Promise<any>; findFirstOrThrow(args?: object): Promise<any>; findMany(args?: object): Promise<any[]>;';

function project(directory: string) {
  const delegates = ['User', 'Asset', 'Post']
    .map((model) => `export interface ${model}Delegate { ${methods} }`)
    .join('\n');
  const stub = `${delegates}
export declare class PrismaClient { constructor(options?: object); user: UserDelegate; asset: AssetDelegate; post: PostDelegate }`;
  const root = `../fixtures/prisma-wide/${directory}/`;
  return {
    files: { [`${root}node_modules/.prisma/client/index.d.ts`]: stub },
    header: `import { PrismaClient } from '${root}node_modules/.prisma/client';\ndeclare const prisma: PrismaClient;\n`,
  };
}

const parsed = project('prisma-app');
const broken = project('broken-app');

function findings(body: string, setup = parsed): Finding[] {
  return lint(setup.header + body, setup.files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports a findUnique that reads only scalar fields of a model with a Json column', () => {
  const [finding, ...rest] = findings(`export async function greeting(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  if (!user) throw new Error('missing');
  return 'Hello ' + user.name;
}`);
  assert.equal(rest.length, 0);
  assert.ok(finding);
  assert.match(finding.message, /findUnique\(\) loads large columns the code never reads \(profile \(Json\)\)/);
  assert.match(finding.message, /select: \{ name: true \}/);
  assert.match(finding.message, /omit: \{ profile: true \}/);
});

test('reports a findFirst on a model with a Bytes column', () => {
  const found = findings(`export async function label(id: number) {
  const asset = await prisma.asset.findFirstOrThrow({ where: { id } });
  return asset.name.toUpperCase();
}
export async function firstName() {
  const asset = await prisma.asset.findFirst({ where: { name: { not: '' } } });
  return asset?.name;
}`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /findFirstOrThrow\(\) .*data \(Bytes\)/);
  assert.match(found[1].message, /findFirst\(\) .*data \(Bytes\)/);
});

test('reports a findMany whose rows are only read through scalar fields', () => {
  const found = findings(`export async function titles() {
  const posts = await prisma.post.findMany({ take: 20 });
  const lines: string[] = [];
  for (const post of posts) lines.push(post.id + ': ' + post.title);
  return lines;
}
export async function ids() {
  const posts = await prisma.post.findMany({ omit: { authorId: true } });
  return posts.map((post) => post.id);
}`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /body \(Text\)/);
  assert.match(found[0].message, /select: \{ id: true, title: true \}/);
});

test('stays silent with select, omit of the large column, or a read of it', () => {
  assert.deepEqual(
    findings(`export async function a(id: number) {
  const user = await prisma.user.findUnique({ where: { id }, select: { name: true } });
  return user?.name;
}
export async function b(id: number) {
  const user = await prisma.user.findUnique({ where: { id }, omit: { profile: true } });
  return user?.name;
}
export async function c(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  return user?.name + JSON.stringify(user?.profile);
}`),
    [],
  );
});

test('stays silent when the result escapes or is read by computed key', () => {
  assert.deepEqual(
    findings(`export async function returned(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  console.log(user?.name);
  return user;
}
export async function spread(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  return { ...user, label: user?.name };
}
export async function computed(id: number, key: 'name' | 'email') {
  const user = await prisma.user.findUnique({ where: { id } });
  return user?.[key];
}
export async function serialized(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  return user?.name + JSON.stringify(user);
}
export async function filtered() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.filter((post) => post.title.length > 3);
}`),
    [],
  );
});

test('stays silent when a row escapes through a shorthand, a var loop binding or the map array parameter', () => {
  assert.deepEqual(
    findings(`export async function shorthand(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  console.log(user?.name);
  return { user };
}
export async function lastPost() {
  const posts = await prisma.post.findMany({ take: 20 });
  for (var post of posts) console.log(post.title);
  return post?.body;
}
export async function withArray() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map((post, index, all) => ({ id: post.id, full: all[index] }));
}
export async function withArguments() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(function (post) {
    return { id: post.id, full: arguments[2] };
  });
}`),
    [],
  );
});

test('stays silent with include and when findMany is left to list-query-overfetch', () => {
  assert.deepEqual(
    findings(`export async function withPosts(id: number) {
  const user = await prisma.user.findUnique({ where: { id }, include: { posts: true } });
  return user?.name;
}
export async function titles() {
  const posts = await prisma.post.findMany({ where: { authorId: 1 } });
  return posts.map((post) => post.title);
}`),
    [],
  );
});

test('stays silent when the schema cannot be parsed', () => {
  assert.deepEqual(
    findings(
      `export async function greeting(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  return user?.name;
}`,
      broken,
    ),
    [],
  );
});

test('stays silent for the whole project when another file builds the client with a global omit', () => {
  const clientFile = '../fixtures/prisma-wide/prisma-app/client.ts';
  const files = {
    ...parsed.files,
    [clientFile]: `import { PrismaClient } from './node_modules/.prisma/client';
export const db = new PrismaClient({ omit: { user: { profile: true } } });`,
  };
  const source = `import { db } from '${clientFile.replace(/\.ts$/, '.js')}';
export async function greeting(id: number) {
  const user = await db.user.findUnique({ where: { id } });
  return user?.name;
}`;
  assert.deepEqual(
    lint(source, files).filter((finding: Finding) => finding.ruleId === RULE_ID),
    [],
  );
  assert.equal(
    lint(source, { ...files, [clientFile]: files[clientFile].replace('omit', 'log') }).filter(
      (finding: Finding) => finding.ruleId === RULE_ID,
    ).length,
    1,
  );
});

test('stays silent when the global omit client is aliased, re-exported or subclassed', () => {
  const clientFile = '../fixtures/prisma-wide/prisma-app/client.ts';
  const reexportFile = '../fixtures/prisma-wide/prisma-app/prisma.ts';
  const reexport = `export { PrismaClient as Client } from './node_modules/.prisma/client';`;
  const clients = [
    `import { PrismaClient as Client } from './node_modules/.prisma/client';
export const db = new Client({ omit: { user: { profile: true } } });`,
    `import { Client } from './prisma.js';
export const db = new Client({ omit: { user: { profile: true } } });`,
    `import { PrismaClient } from './node_modules/.prisma/client';
class Database extends PrismaClient {
  constructor() {
    super({ omit: { user: { profile: true } } });
  }
}
export const db = new Database();`,
  ];
  const source = `import { db } from '${clientFile.replace(/\.ts$/, '.js')}';
export async function greeting(id: number) {
  const user = await db.user.findUnique({ where: { id } });
  return user?.name;
}`;
  for (const client of clients) {
    const files = { ...parsed.files, [reexportFile]: reexport, [clientFile]: client };
    assert.deepEqual(
      lint(source, files).filter((finding: Finding) => finding.ruleId === RULE_ID),
      [],
      client,
    );
  }
});

test('stays silent when the client receives its global omit through an options variable', () => {
  const clientFile = '../fixtures/prisma-wide/prisma-app/client.ts';
  const source = `import { db } from '${clientFile.replace(/\.ts$/, '.js')}';
export async function greeting(id: number) {
  const user = await db.user.findUnique({ where: { id } });
  return user?.name;
}`;
  const findingsWith = (client: string) =>
    lint(source, { ...parsed.files, [clientFile]: client }).filter((finding: Finding) => finding.ruleId === RULE_ID);
  const quiet = [
    `import { PrismaClient } from './node_modules/.prisma/client';
const options = { omit: { user: { profile: true } } };
export const db = new PrismaClient(options);`,
    `import { PrismaClient as Client } from './node_modules/.prisma/client';
const options = { omit: { user: { profile: true } } };
export const db = new Client(options);`,
    `import { PrismaClient } from './node_modules/.prisma/client';
declare function loadOptions(): object;
const options = loadOptions();
export const db = new PrismaClient(options);`,
  ];
  for (const client of quiet) assert.deepEqual(findingsWith(client), [], client);
  const reported = `import { PrismaClient } from './node_modules/.prisma/client';
const options = { log: ['query'] };
export const db = new PrismaClient(options);`;
  assert.equal(findingsWith(reported).length, 1);
});

test('follows && presence checks, field writes and false or empty omit entries', () => {
  const found = findings(`export async function guarded(id: number) {
  const user = await prisma.user.findUnique({ where: { id } });
  return user && user.name;
}
export async function renamed(id: number) {
  const user = await prisma.user.findUniqueOrThrow({ where: { id } });
  user.profile = null;
  return user.name;
}
export async function keptProfile(id: number) {
  const user = await prisma.user.findUnique({ where: { id }, omit: { profile: false } });
  return user?.name;
}
export async function emptyOmit() {
  const posts = await prisma.post.findMany({ omit: {} });
  return posts.map((post) => post.title);
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [4, 8, 13, 17],
  );
  assert.match(found[0].message, /Use select: \{ name: true \}/);
  assert.match(found[1].message, /profile \(Json\)/);
  assert.match(found[2].message, /profile \(Json\)/);
  assert.match(found[3].message, /body \(Text\)/);
});

test('follows one-parameter function expressions and destructured fields by their reads', () => {
  const found = findings(`export async function titles() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(function (post) {
    return post.title;
  });
}
export async function unusedBody() {
  const posts = await prisma.post.findMany({ take: 20 });
  const ids: number[] = [];
  for (const { id, body } of posts) ids.push(id);
  return ids;
}
export async function shadowed() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map((post) => [post.id].map((post) => post));
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [4, 10, 16],
  );
  assert.match(found[1].message, /select: \{ id: true \}/);
});

test('ignores plain writes to destructured fields but counts compound assignments as reads', () => {
  const found = findings(`export async function writeBody() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(({ id, body }) => {
    body = '';
    return id;
  });
}
export async function appendToBody() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(({ id, body }) => {
    body += '!';
    return id;
  });
}`);
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 4);
  assert.match(found[0].message, /body \(Text\)/);
  assert.match(found[0].message, /select: \{ id: true \}/);
});

test('stays silent for function expressions that reach the array and for read destructured fields', () => {
  assert.deepEqual(
    findings(`export async function withThis() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(function (post) {
    return post.id;
  }, posts);
}
export async function withArguments() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(function (post) {
    return arguments.length + post.id;
  });
}
export async function readBody() {
  const posts = await prisma.post.findMany({ take: 20 });
  const lines: string[] = [];
  for (const { id, body } of posts) lines.push(id + body);
  return lines;
}
export async function noRows() {
  const posts = await prisma.post.findMany({ take: 0 });
  return posts.map((post) => post.id);
}`),
    [],
  );
});

test('reports a findMany left to list-query-overfetch only when that rule is off', () => {
  const source = `${parsed.header}export async function titles() {
  const posts = await prisma.post.findMany({ where: { authorId: 1 } });
  return posts.map((post) => post.title);
}`;
  const handedOff = lint(source, parsed.files);
  assert.deepEqual(
    handedOff.map((finding: Finding) => finding.ruleId).filter((id) => id === RULE_ID || id === 'list-query-overfetch'),
    ['list-query-overfetch'],
  );
  const withoutList = lint(source, parsed.files, {
    performanceRuleEnabled: (rule: string) => rule !== 'list-query-overfetch',
  }).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.equal(withoutList.length, 1);
  assert.match(withoutList[0].message, /findMany\(\) .*body \(Text\)/);
});

test('reads SQLite and MongoDB schemas without handing off queries the list rule cannot resolve', () => {
  for (const directory of ['sqlite-app', 'mongodb-app']) {
    const found = findings(
      `export async function greeting(id: string) {
  const user = await prisma.user.findFirst({ where: { name: id } });
  return user?.name;
}
export async function names() {
  const users = await prisma.user.findMany({ where: { name: 'fixture' } });
  return users.map((user) => user.name);
}`,
      project(directory),
    );
    assert.equal(found.length, 2, directory);
    assert.match(found[0].message, /profile \(Json\)/);
    assert.match(found[1].message, /findMany\(\) .*profile \(Json\)/);
  }
});

test('counts unread destructuring defaults as reads of their loaded values', () => {
  assert.deepEqual(
    findings(`declare function fallback(): string;
export async function titles() {
  const posts = await prisma.post.findMany({ take: 20 });
  return posts.map(({ id, body = fallback() }) => id);
}`),
    [],
  );
});

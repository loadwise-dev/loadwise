import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { lint, withProgram } from '../helpers.js';
import { collectPhase5PerfFindings } from '../../../lib/performance/request/phase5-rules.js';
import { typeFromPackage } from '../../../lib/performance/analysis/package-types.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding, PerformanceRuleContext, ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

function runPhase5(sourceFile: SourceFile, program: ProgramAdapter): Finding[] {
  const checker = program.getTypeChecker();
  const found: Finding[] = [];
  const context: PerformanceRuleContext = {
    checker,
    program,
    strictNullChecks: true,
    verbatimModuleSyntax: false,
    fireAndForgetNames: new Set(),
    isRepeated: () => false,
    isPackageType: (node: Node, packages: readonly string[], typeNames?: readonly string[]) =>
      typeFromPackage(checker.getTypeAtLocation(node), packages, typeNames),
    report(node: Node, ruleId: string, message: string, contextualReason?: string) {
      const { line, character } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      found.push({
        file: sourceFile.fileName,
        line: line + 1,
        column: character + 1,
        ruleId,
        message,
        contextualReason,
      });
    },
  };
  collectPhase5PerfFindings(sourceFile, context);
  return found;
}

function findingsFor(source: string, ruleId: string, files: FileMap = {}, fileName = 'main.ts'): Finding[] {
  const isTsx = fileName.endsWith('.tsx');
  const allFiles: FileMap = fileName === 'main.ts' ? files : { ...files, [fileName]: source };
  const mainSource = fileName === 'main.ts' ? source : '';
  return withProgram(
    mainSource,
    allFiles,
    (program: ProgramAdapter, mainFile: SourceFile) => {
      const target =
        fileName === 'main.ts' ? mainFile : program.getSourceFiles?.().find((sf) => sf.fileName.endsWith(fileName));
      assert.ok(target, `Expected source file ${fileName}`);
      return runPhase5(target, program).filter((f) => f.ruleId === ruleId);
    },
    isTsx ? { jsx: ts.JsxEmit.ReactJSX } : {},
  );
}

const mongooseStub: FileMap = {
  'node_modules/mongoose/index.d.ts': `
    export interface Query<T> {
      lean(enabled?: boolean): Promise<T>;
      select(fields: string): Query<T>;
      setOptions(options: unknown): Query<T>;
      sort(arg: unknown): Query<T>;
      limit(n: number): Query<T>;
      exec(): Promise<T>;
    }
    export interface Doc {
      name: string;
      save(): Promise<this>;
      markModified(path: string): void;
      toObject(): { name: string };
    }
    export interface Model<T> {
      find(filter?: unknown, projection?: unknown, options?: unknown): Query<T[]>;
      findOne(filter?: unknown, projection?: unknown, options?: unknown): Query<T | null>;
      findById(id: unknown, projection?: unknown, options?: unknown): Query<T | null>;
    }
  `,
};

// --- 1. unbounded-promise-all --------------------------------------------------------------------

test('unbounded-promise-all flags Promise.all over mapped array or dynamic iterable', () => {
  const mapped = `async function loadAll(req: { body: { ids: string[] } }, fetchUser: (id: string) => Promise<unknown>) {
    return Promise.all(req.body.ids.map((id) => fetchUser(id)));
  }`;
  assert.equal(findingsFor(mapped, 'unbounded-promise-all').length, 1);

  const dynamicList = `async function run(tasks: Promise<unknown>[]) {
    return Promise.all(tasks);
  }`;
  assert.equal(findingsFor(dynamicList, 'unbounded-promise-all').length, 1);
});

test('unbounded-promise-all distinguishes resolved batches from promises returned in a collection', () => {
  const source = `
    async function readBatches(read: (id: string) => Promise<{ link: string }>, ids: string[]) {
      const links: unknown[] = [];
      for (let index = 0; index < ids.length; index += 5) {
        links.push(...await Promise.all(ids.slice(index, index + 5).map(read)));
      }
      return links;
    }
    async function finish(read: (id: string) => Promise<{ link: string }>, ids: string[],
      pending: () => Promise<Promise<{ link: string }>[]>, unknown: () => Promise<unknown[]>) {
      const links = await readBatches(read, ids);
      await Promise.all(links);
      const outstanding = await pending();
      await Promise.all(outstanding);
      const unknownItems = await unknown();
      await Promise.all(unknownItems);
    }
  `;
  assert.deepEqual(
    findingsFor(source, 'unbounded-promise-all').map(({ line }) => line),
    [14, 16],
  );
});

test('unbounded-promise-all keeps unproven or subsequently mutated await results visible', () => {
  const source = `
    async function readBatches(ids: string[]) {
      const values: unknown[] = [];
      for (let index = 0; index < ids.length; index += 5) {
        values.push(...await Promise.all(ids.slice(index, index + 5).map(async (id) => id)));
      }
      return values;
    }
    async function finish(ids: string[], loadNumbers: () => Promise<number[]>, loadOpaque: () => Promise<{}[]>) {
      const values = await readBatches(ids);
      const alias = values;
      alias.push(...ids.map(async (id) => id));
      await Promise.all(values);
      const numbers = await loadNumbers();
      await Promise.all(numbers);
      const opaque = await loadOpaque();
      await Promise.all(opaque);
    }
  `;
  assert.deepEqual(
    findingsFor(source, 'unbounded-promise-all').map(({ line }) => line),
    [13, 17],
  );
});

test('unbounded-promise-all keeps accumulators shared outside the helper visible', () => {
  const source = `
    const shared: unknown[] = [];
    async function readBatches(ids: string[], read: (id: string) => Promise<unknown>) {
      for (let index = 0; index < ids.length; index += 5) {
        shared.push(...await Promise.all(ids.slice(index, index + 5).map(read)));
      }
      return shared;
    }
    async function finish(ids: string[], read: (id: string) => Promise<unknown>) {
      const values = await readBatches(ids, read);
      shared.push(...ids.map(read));
      await Promise.all(values);
    }
  `;
  const closure = `function makeHandler() {${source}\nreturn finish;\n}`;
  for (const candidate of [source, closure]) {
    assert.deepEqual(
      lint(candidate)
        .filter(({ ruleId }) => ruleId === 'unbounded-promise-all')
        .map(({ ruleId, line, column }) => [ruleId, line, column]),
      [['unbounded-promise-all', 12, 13]],
    );
  }
});

test('unbounded-promise-all stays quiet for small array literals, p-limit, and chunking loops', () => {
  const smallLiteral = `async function loadPair(a: () => Promise<number>, b: () => Promise<string>) {
    return Promise.all([a(), b()]);
  }`;
  assert.equal(findingsFor(smallLiteral, 'unbounded-promise-all').length, 0);

  const withPLimit = `import pLimit from 'p-limit';
  const limit = pLimit(5);
  async function loadAll(ids: string[], fetchUser: (id: string) => Promise<unknown>) {
    return Promise.all(ids.map((id) => limit(() => fetchUser(id))));
  }`;
  assert.equal(findingsFor(withPLimit, 'unbounded-promise-all').length, 0);

  const chunked = `async function loadChunked(ids: string[], fetchUser: (id: string) => Promise<unknown>) {
    for (let i = 0; i < ids.length; i += 10) {
      await Promise.all(ids.slice(i, i + 10).map((id) => fetchUser(id)));
    }
  }`;
  assert.equal(findingsFor(chunked, 'unbounded-promise-all').length, 0);
});

// --- 2. mongoose-missing-lean --------------------------------------------------------------------

test('mongoose-missing-lean flags read queries returned or serialized without .lean()', () => {
  const directReturn = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  export async function listUsers() {
    return await User.find({ active: true }).select('name');
  }`;
  assert.equal(findingsFor(directReturn, 'mongoose-missing-lean', mongooseStub).length, 1);

  const serialized = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  export async function getUser(req: { params: { id: string } }, res: { json: (v: unknown) => void }) {
    const user = await User.findById(req.params.id);
    res.json(user);
  }`;
  assert.equal(findingsFor(serialized, 'mongoose-missing-lean', mongooseStub).length, 1);
});

test('mongoose-missing-lean stays quiet with .lean(), document mutation, or Array.find', () => {
  const withLean = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  export async function listUsers() {
    return await User.find({ active: true }).lean();
  }`;
  assert.equal(findingsFor(withLean, 'mongoose-missing-lean', mongooseStub).length, 0);

  const withSave = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  export async function updateUser(id: string) {
    const user = await User.findOne({ _id: id });
    if (user) {
      user.name = 'updated';
      await user.save();
    }
    return user;
  }`;
  assert.equal(findingsFor(withSave, 'mongoose-missing-lean', mongooseStub).length, 0);

  const arrayFind = `export function pick(items: { id: string }[], id: string) {
    return items.find((item) => item.id === id);
  }`;
  assert.equal(findingsFor(arrayFind, 'mongoose-missing-lean').length, 0);
});

test('mongoose-missing-lean reads effective lean query options without treating projections as options', () => {
  const source = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  declare const unknownOptions: Record<string, unknown>;
  const leanOptions = { lean: true };
  function directOptions() { return User.find({}, null, { lean: true }); }
  function namedOptions() { return User.findOne({}, null, leanOptions); }
  function spreadOptions() { return User.findById('id', null, { ...leanOptions, sort: 'name' }); }
  function projection() { return User.find({}, { lean: true }); }
  function overridden() { return User.find({}, null, { ...leanOptions, lean: false }); }
  function unknownOverride() { return User.find({}, null, { lean: true, ...unknownOptions }); }
  function disabledChain() { return User.find({}, null, { lean: true }).lean(false); }
  function mutatedOptions() {
    const options = { lean: true };
    options.lean = false;
    return User.find({}, null, options);
  }
  function disabledOptions() { return User.find({}, null, { lean: true }).setOptions({ lean: false }); }
  function chainedOptions() { return User.find({}).setOptions({ lean: true }); }`;
  assert.deepEqual(
    findingsFor(source, 'mongoose-missing-lean', mongooseStub).map(({ line }) => line),
    [8, 9, 10, 11, 15, 17],
  );
});

test('mongoose-missing-lean distinguishes local repository methods from hydrated Mongoose reads', () => {
  const source = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  class LeanRepository {
    find() { return User.find({}).lean(); }
    findOne(query: object): Promise<Doc | null>;
    findOne(query: object) { return this.findOneProjected(query); }
    private findOneProjected(query: object) { return User.findOne(query).lean(); }
  }
  class LeanCaller extends LeanRepository {
    readMany() { return this.find(); }
    readOne() { return this.findOne({}); }
  }
  class HydratedRepository {
    async findOne() {
      const query = User.findOne({});
      const document = await query;
      return document?.toObject();
    }
    readOne() { return this.findOne(); }
  }
  function unrelated() {
    const store = { findOne: () => ({ name: 'value' }) };
    return store.findOne();
  }`;
  assert.deepEqual(
    findingsFor(source, 'mongoose-missing-lean', mongooseStub).map(({ line }) => line),
    [19],
  );
});

test('mongoose-missing-lean follows the query result binding when another branch uses the same name', () => {
  const source = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  async function buildFilter(includeUsers: boolean) {
    if (includeUsers) {
      const result = await User.find({}, { lean: true });
      return result.map((user) => user.name);
    }
    const result = ['fallback'];
    return result;
  }`;
  assert.equal(findingsFor(source, 'mongoose-missing-lean', mongooseStub).length, 0);
});

test('mongoose-missing-lean keeps documents used through bracket writes or document methods hydrated', () => {
  const source = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  async function serialize(key: 'name', res: { json(value: unknown): void }) {
    const clean = await User.findOne({});
    const renamed = await User.findOne({});
    const saved = await User.findOne({});
    const deleted = await User.findOne({});
    if (renamed) renamed[key] += '!';
    if (saved) await saved['save']();
    if (deleted) delete (deleted as Partial<Doc>).name;
    res.json(clean); res.json(renamed); res.json(saved); res.json(deleted);
  }`;
  assert.deepEqual(
    findingsFor(source, 'mongoose-missing-lean', mongooseStub).map(({ line }) => line),
    [4],
  );
});

test('mongoose-missing-lean leaves repository consumers without a Mongoose import quiet', () => {
  const source = `import { UserRepository } from './repository.js';
  export function resolveUser(repository: UserRepository) {
    return repository.findOne();
  }`;
  const repository = `import type { Model, Doc } from 'mongoose';
  declare const User: Model<Doc>;
  export class UserRepository {
    async findOne() {
      const document = await User.findOne({});
      return document?.toObject();
    }
  }`;
  assert.equal(
    findingsFor(source, 'mongoose-missing-lean', { ...mongooseStub, 'repository.ts': repository }).length,
    0,
  );
});

// --- 3. graphql-n-plus-one-resolver --------------------------------------------------------------

test('graphql-n-plus-one-resolver flags @ResolveField and resolver map field queries without DataLoader', () => {
  const nestResolver = `function ResolveField() { return (_t: unknown, _k: string, _d: PropertyDescriptor) => {}; }
  function Parent() { return (_t: unknown, _k: string, _i: number) => {}; }
  class UserResolver {
    constructor(private prisma: { post: { findMany: (q: unknown) => Promise<unknown[]> } }) {}
    @ResolveField()
    async posts(@Parent() user: { id: string }) {
      return this.prisma.post.findMany({ where: { userId: user.id } });
    }
  }`;
  assert.equal(findingsFor(nestResolver, 'graphql-n-plus-one-resolver').length, 1);

  const mapResolver = `export const resolvers = {
    Post: {
      author: async (post: { authorId: string }, _args: unknown, ctx: { db: { user: { findUnique: (q: unknown) => Promise<unknown> } } }) => {
        return ctx.db.user.findUnique({ where: { id: post.authorId } });
      },
    },
  };`;
  assert.equal(findingsFor(mapResolver, 'graphql-n-plus-one-resolver').length, 1);
});

test('graphql-n-plus-one-resolver stays quiet with DataLoader .load() or root Query resolvers', () => {
  const withDataLoader = `function ResolveField() { return (_t: unknown, _k: string, _d: PropertyDescriptor) => {}; }
  class UserResolver {
    constructor(private postsLoader: { load: (id: string) => Promise<unknown[]> }) {}
    @ResolveField()
    async posts(user: { id: string }) {
      return this.postsLoader.load(user.id);
    }
  }`;
  assert.equal(findingsFor(withDataLoader, 'graphql-n-plus-one-resolver').length, 0);

  const rootQuery = `export const resolvers = {
    Query: {
      users: async (_parent: unknown, _args: unknown, ctx: { db: { user: { findMany: () => Promise<unknown[]> } } }) => {
        return ctx.db.user.findMany();
      },
    },
  };`;
  assert.equal(findingsFor(rootQuery, 'graphql-n-plus-one-resolver').length, 0);
});

test('graphql-n-plus-one-resolver ignores in-memory get calls and still reports the following repository query', () => {
  const resolver = `declare function ResolveField(): MethodDecorator;
  class RuntimeSettings {
    get<Key extends 'enabled'>(key: Key): { enabled: boolean }[Key] {
      return { enabled: true }[key];
    }
  }
  export class UserResolver {
    constructor(
      private readonly settings: RuntimeSettings,
      private readonly repository: { findOne(id: string): Promise<unknown> },
    ) {}
    @ResolveField()
    enabled() {
      return this.settings.get('enabled');
    }
    @ResolveField()
    async details(user: { id: string }) {
      if (!this.settings.get('enabled')) return undefined;
      return this.repository.findOne(user.id);
    }
  }`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [19],
  );
});

test('graphql-n-plus-one-resolver distinguishes an async client get from a cached promise', () => {
  const resolver = `declare function ResolveField(): MethodDecorator;
  export class UserResolver {
    constructor(
      private readonly client: { get(path: string): Promise<unknown> },
      private readonly cache: Map<string, Promise<unknown>>,
    ) {}
    @ResolveField()
    details(user: { id: string }) {
      return this.client.get('/details/' + user.id);
    }
    @ResolveField()
    cachedDetails(user: { id: string }) {
      return this.cache.get(user.id);
    }
  }`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [9],
  );
});

test('graphql-n-plus-one-resolver keeps typed HTTP clients whose get does not return a promise', () => {
  const resolver = `import type { HttpService } from '@nestjs/axios';
  declare function ResolveField(): MethodDecorator;
  export class UserResolver {
    constructor(private readonly transport: HttpService) {}
    @ResolveField()
    details(user: { id: string }) {
      return this.transport.get('/details/' + user.id);
    }
  }`;
  const packages = {
    'node_modules/@nestjs/axios/index.d.ts': 'export interface HttpService { get(url: string): { subscribe(): void } }',
  };
  assert.equal(findingsFor(resolver, 'graphql-n-plus-one-resolver', packages).length, 1);
});

test('graphql-n-plus-one-resolver reports a project method that directly queries for the parent', () => {
  const resolver = `declare function ResolveField(): MethodDecorator;
  declare function Parent(): ParameterDecorator;
  class DetailsService {
    constructor(private readonly repository: { findUniqueOrThrow(id: string): Promise<unknown> }) {}
    readDetails(id: string) {
      return this.repository.findUniqueOrThrow(id);
    }
    async readCached(id: string) {
      const lazyQuery = () => this.repository.findUniqueOrThrow(id);
      return { id };
    }
  }
  export class UserResolver {
    constructor(private readonly detailsService: DetailsService) {}
    @ResolveField()
    details(@Parent() user: { id: string }) {
      const input = { id: user.id };
      return this.detailsService.readDetails(input.id);
    }
    @ResolveField()
    cachedDetails(@Parent() user: { id: string }) {
      return this.detailsService.readCached(user.id);
    }
  }`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [18],
  );
});

test('graphql-n-plus-one-resolver ignores delegated lookups without a parent-dependent argument', () => {
  const resolver = `declare function ResolveField(): MethodDecorator;
  declare function Parent(): ParameterDecorator;
  class SettingsService {
    constructor(private readonly repository: { findMany(q: unknown): Promise<unknown[]> }) {}
    listSettings(filter: unknown) {
      return this.repository.findMany(filter);
    }
  }
  export class InfraResolver {
    constructor(private readonly settings: SettingsService) {}
    @ResolveField()
    config(args: { category: string }) {
      return this.settings.listSettings(args);
    }
    @ResolveField()
    globalConfig(@Parent() infra: { id: string }) {
      return this.settings.listSettings({ category: 'global' });
    }
  }`;
  assert.equal(findingsFor(resolver, 'graphql-n-plus-one-resolver').length, 0);
});

test('graphql-n-plus-one-resolver follows a list parent key through short service hops', () => {
  const resolver = `
    import type { PrismaClient } from '@prisma/client';
    declare function Resolver(type: () => unknown): ClassDecorator;
    declare function Query(type: () => unknown): MethodDecorator;
    declare function ResolveField(): MethodDecorator;
    declare function Parent(): ParameterDecorator;
    class Team { id!: string; }
    class SingleTeam { id!: string; }
    class Repository {
      constructor(private readonly prisma: PrismaClient, private readonly cache: { findUnique(key: string): unknown }) {}
      async read(key: string) {
        return this.prisma.member.findUnique({ where: { teamId: key } });
      }
      async readOptions(options: { parentId: string; key: string }) {
        return this.prisma.member.findUnique({ where: { teamId: options.key } });
      }
      readCached(key: string) { return this.cache.findUnique(key); }
      unexecuted(key: string) { this.prisma.member.findUnique({ where: { teamId: key } }); }
    }
    class MemberService {
      constructor(private readonly repository: Repository, private readonly loader: {load(key: string): Promise<unknown>}) {}
      async findTeamRole(id: string) {
        const key = id;
        return this.repository.read(key);
      }
      async destructuredParentKey(id: string) {
        const { lookupKey: alias } = { parentId: 'global', lookupKey: id };
        return this.repository.read(alias);
      }
      async destructuredConstantKey(id: string) {
        const { lookupKey } = { parentId: id, lookupKey: 'global' };
        return this.repository.read(lookupKey);
      }
      async reassignedKey(id: string) {
        id = 'global';
        return this.repository.read(id);
      }
      async mutatedContainer(id: string) {
        const options = { key: id };
        options.key = 'global';
        return this.repository.read(options.key);
      }
      async forwardedContainer(id: string) {
        return this.repository.readOptions({ parentId: id, key: 'global' });
      }
      async selectedParentMember(id: string) {
        const options = { key: id, other: 'global' };
        return this.repository.read(options.key);
      }
      async selectedConstantMember(id: string) {
        const options = { parentId: id, key: 'global' };
        return this.repository.read(options.key);
      }
      async ignoredKey(id: string) {
        return this.repository.read('global');
      }
      async cached(id: string) { return this.repository.readCached(id); }
      async unexecuted(id: string) { this.repository.unexecuted(id); }
      async name(id: string) { return id.toUpperCase(); }
      async loaded(id: string) { return this.loader.load(id); }
    }
    @Resolver(() => Team)
    class TeamsResolver {
      constructor(private readonly service: MemberService) {}
      @Query(() => [Team])
      teams(): Team[] { return []; }
      @ResolveField()
      async role(@Parent() team: Team) {
        return this.service.findTeamRole(team.id); // report
      }
      @ResolveField()
      async destructuredRole(@Parent() team: Team) {
        return this.service.destructuredParentKey(team.id); // report
      }
      @ResolveField()
      async destructuredConstantRole(@Parent() team: Team) {
        return this.service.destructuredConstantKey(team.id);
      }
      @ResolveField()
      async reassignedRole(@Parent() team: Team) {
        return this.service.reassignedKey(team.id);
      }
      @ResolveField()
      async mutatedContainerRole(@Parent() team: Team) {
        return this.service.mutatedContainer(team.id);
      }
      @ResolveField()
      async forwardedContainerRole(@Parent() team: Team) {
        return this.service.forwardedContainer(team.id);
      }
      @ResolveField()
      async selectedParentMemberRole(@Parent() team: Team) {
        return this.service.selectedParentMember(team.id); // report
      }
      @ResolveField()
      async selectedConstantMemberRole(@Parent() team: Team) {
        return this.service.selectedConstantMember(team.id);
      }
      @ResolveField()
      async globalRole(@Parent() team: Team) { return this.service.ignoredKey(team.id); }
      @ResolveField()
      async cached(@Parent() team: Team) { return this.service.cached(team.id); }
      @ResolveField()
      async unexecuted(@Parent() team: Team) { return this.service.unexecuted(team.id); }
      @ResolveField()
      async name(@Parent() team: Team) { return this.service.name(team.id); }
      @ResolveField()
      async loaded(@Parent() team: Team) { return this.service.loaded(team.id); }
    }
    @Resolver(() => SingleTeam)
    class SingleTeamResolver {
      constructor(private readonly service: MemberService) {}
      @Query(() => SingleTeam)
      team(): SingleTeam { return new SingleTeam(); }
      @ResolveField()
      async role(@Parent() team: SingleTeam) { return this.service.findTeamRole(team.id); }
    }`;
  const expected = resolver.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver', {
      'node_modules/@prisma/client/index.d.ts':
        'export interface MemberDelegate { findUnique(query: unknown): Promise<unknown> } export class PrismaClient { member: MemberDelegate }',
    }).map(({ line }) => line),
    expected,
  );
});

test('graphql-n-plus-one-resolver resolves element-access keys as expressions', () => {
  const resolver = `
    declare function Resolver(type: () => unknown): ClassDecorator;
    declare function Query(type: () => unknown): MethodDecorator;
    declare function ResolveField(): MethodDecorator;
    declare function Parent(): ParameterDecorator;
    class Team { id!: string; }
    class SingleTeam { id!: string; }
    class LookupService {
      constantKeySelectsSafeMember(id: string) {
        const key = 'shared';
        const request = { key: id, shared: 'https://example.test/shared' };
        return fetch(request[key]);
      }
      constantKeySelectsParentMember(id: string) {
        const key = 'target';
        const request = { target: \`https://example.test/\${id}\`, shared: 'https://example.test/shared' };
        return fetch(request[key]);
      }
      constantCallResult(id: string) {
        return fetch(this.sharedUrl(id));
      }
      sharedUrl(_id: string) { return 'https://example.test/shared'; }
      identityCallResult(id: string) {
        return fetch(this.echo(id));
      }
      echo(value: string) { return value; }
    }
    @Resolver(() => Team)
    export class TeamResolver {
      constructor(private readonly lookups: LookupService) {}
      @Query(() => [Team])
      teams() { return []; }
      @ResolveField()
      safe(@Parent() team: Team) { return this.lookups.constantKeySelectsSafeMember(team.id); }
      @ResolveField()
      unsafe(@Parent() team: Team) { return this.lookups.constantKeySelectsParentMember(team.id); } // report
      @ResolveField()
      safeCall(@Parent() team: Team) { return this.lookups.constantCallResult(team.id); }
      @ResolveField()
      unsafeCall(@Parent() team: Team) { return this.lookups.identityCallResult(team.id); } // report
    }`;
  const expected = resolver.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  const found = findingsFor(resolver, 'graphql-n-plus-one-resolver');
  assert.deepEqual(
    found.map(({ line }) => line),
    expected,
  );
});

test('graphql-n-plus-one-resolver distinguishes collection deletes from delegated I/O', () => {
  const resolver = `const entries = new Map<string, string>();
const seen = new Set<string>();
const weakEntries = new WeakMap<object, string>();
const weakSeen = new WeakSet<object>();
declare const http: { delete(path: string): Promise<unknown> };
declare const db: { delete(filter: { id: string }): Promise<unknown> };
class DetailsService {
  async take(id: string, key: object) {
    const entry = entries.get(id);
    entries.delete(id);
    seen.delete(id);
    weakEntries.delete(key);
    weakSeen.delete(key);
    return entry;
  }
  async deleteViaHttp(id: string) { return http.delete('/entries/' + id); }
  async deleteViaDb(id: string) { return db.delete({ id }); }
}
const details = new DetailsService();
export const resolvers = {
  User: {
    cached: (parent: { id: string }) => details.take(parent.id, parent),
    directCache: (parent: { id: string }) => entries.delete(parent.id),
    remote: (parent: { id: string }) => details.deleteViaHttp(parent.id),
    persisted: (parent: { id: string }) => details.deleteViaDb(parent.id),
  },
};`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [24, 25],
  );
});

test('graphql-n-plus-one-resolver flags unbatched queries alongside DataLoader and ignores Array.find with named predicate', () => {
  const resolver = `declare const db: { orders: { findMany(q: unknown): Promise<unknown[]> } };
declare const userLoader: { load(id: string): Promise<unknown> };
const cachedItems = [{ id: '1', name: 'a' }];
const byParent = (id: string) => (item: { id: string }) => item.id === id;
export const resolvers = {
  Order: {
    details: async (parent: { id: string; userId: string }) => {
      const user = await userLoader.load(parent.userId);
      const orders = await db.orders.findMany({ where: { userId: parent.id } });
      return { user, orders };
    },
    inMemory: (parent: { id: string }) => cachedItems.find(byParent(parent.id)),
  },
};`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [9],
  );
});

test('graphql-n-plus-one-resolver ignores readonly array searches and extracted batch callbacks', () => {
  const resolver = `declare const db: { users: { findMany(q: unknown): Promise<unknown[]> } };
declare class DataLoader<K, V> { constructor(batch: (keys: readonly K[]) => Promise<V[]>); load(key: K): Promise<V>; }
declare const ctx: { cachedItems: readonly { id: string }[]; optionalItems?: { id: string }[]; loader?: DataLoader<string, unknown> };
const matchesParent = (item: { id: string }) => item.id === '1';
export const resolvers = {
  Order: {
    cached: (parent: { id: string }) => ctx.cachedItems.find(matchesParent),
    optional: (parent: { id: string }) => ctx.optionalItems?.find(matchesParent),
    viaLoader: (parent: { id: string }) => {
      const batch = async (keys: readonly string[]) => db.users.findMany({ where: { id: { in: keys } } });
      ctx.loader ??= new DataLoader(batch);
      return ctx.loader.load(parent.id);
    },
  },
};`;
  assert.equal(findingsFor(resolver, 'graphql-n-plus-one-resolver').length, 0);
});

test('graphql-n-plus-one-resolver ignores namespaced DataLoader batch callbacks but flags direct queries', () => {
  const resolver = `declare const db: { users: { findMany(q: unknown): Promise<unknown[]> } };
declare const loaders: { DataLoader: new (batch: (keys: readonly string[]) => Promise<unknown[]>) => { load(key: string): Promise<unknown> } };
export const resolvers = {
  Order: {
    viaLoader: (parent: { id: string }) =>
      new loaders.DataLoader(async (keys) => db.users.findMany({ where: { id: { in: keys } } })).load(parent.id),
    direct: (parent: { id: string }) => db.users.findMany({ where: { id: parent.id } }),
  },
};`;
  assert.deepEqual(
    findingsFor(resolver, 'graphql-n-plus-one-resolver').map(({ line }) => line),
    [7],
  );
});

// --- 4. react-context-value-recreated ------------------------------------------------------------

test('react-context-value-recreated flags inline object and array literals in Provider value', () => {
  const tsxObj = `declare const AuthContext: { Provider: (props: { value: unknown; children?: unknown }) => unknown; Consumer: unknown };
  export function App({ user, logout }: { user: unknown; logout: () => void }) {
    return <AuthContext.Provider value={{ user, logout }}>hi</AuthContext.Provider>;
  }`;
  assert.equal(findingsFor(tsxObj, 'react-context-value-recreated', {}, 'app.tsx').length, 1);

  const tsxArr = `declare const ThemeContext: { Provider: (props: { value: unknown; children?: unknown }) => unknown; Consumer: unknown };
  export function App({ theme, setTheme }: { theme: string; setTheme: (t: string) => void }) {
    return <ThemeContext.Provider value={[theme, setTheme]}>hi</ThemeContext.Provider>;
  }`;
  assert.equal(findingsFor(tsxArr, 'react-context-value-recreated', {}, 'app.tsx').length, 1);
});

test('react-context-value-recreated supports React 19 direct context syntax and skips lookalikes', () => {
  const react19 = `declare function createContext<T>(v: T): (props: { value: T; children?: unknown }) => unknown;
  const ThemeContext = createContext({ dark: false });
  export function App({ dark }: { dark: boolean }) {
    return <ThemeContext value={{ dark }}>hi</ThemeContext>;
  }`;
  const react19Findings = findingsFor(react19, 'react-context-value-recreated', {}, 'app.tsx');
  assert.equal(react19Findings.length, 1);
  assert.equal(react19Findings[0]?.line, 4);
  assert.equal(react19Findings[0]?.column, 26);

  const lookalike = `const Fake = { Provider: (props: { value: unknown; children?: unknown }) => null };
  declare function OtherComponent(props: { value: unknown; children?: unknown }): unknown;
  export function App() {
    return <><Fake.Provider value={{ a: 1 }}>x</Fake.Provider><OtherComponent value={{ b: 2 }} /></>;
  }`;
  assert.equal(findingsFor(lookalike, 'react-context-value-recreated', {}, 'app.tsx').length, 0);

  const localFactory = `function createContext() {
    return function Widget(props: { value: unknown }) { return null; };
  }
  const Widget = createContext();
  interface Context { (props: { value: unknown }): null }
  declare const Other: Context;
  export function App() {
    return <><Widget value={{ count: 1 }} /><Other value={{ count: 1 }} /></>;
  }`;
  assert.equal(findingsFor(localFactory, 'react-context-value-recreated', {}, 'app.tsx').length, 0);

  const moduleLevel = `declare function createContext<T>(v: T): (props: { value: T }) => unknown;
  const ThemeContext = createContext({ dark: false });
  export const staticTree = <ThemeContext value={{ dark: true }} />;`;
  assert.equal(findingsFor(moduleLevel, 'react-context-value-recreated', {}, 'app.tsx').length, 0);
});

test('react-context-value-recreated stays quiet when value is memoized', () => {
  const memoized = `declare function useMemo<T>(fn: () => T, deps: unknown[]): T;
  declare const AuthContext: { Provider: (props: { value: unknown; children?: unknown }) => unknown; Consumer: unknown };
  export function App({ user, logout }: { user: unknown; logout: () => void }) {
    const value = useMemo(() => ({ user, logout }), [user, logout]);
    return <AuthContext.Provider value={value}>hi</AuthContext.Provider>;
  }`;
  assert.equal(findingsFor(memoized, 'react-context-value-recreated', {}, 'app.tsx').length, 0);
});

// --- 5. node-event-listener-leak -----------------------------------------------------------------

test('node-event-listener-leak flags uncleaned listeners in handlers, loops, and hooks', () => {
  const inHandler = `declare const eventBus: { on: (ev: string, fn: () => void) => void };
  export function handler(req: unknown, res: { write: (s: string) => void }) {
    eventBus.on('tick', () => res.write('tick'));
  }`;
  assert.equal(findingsFor(inHandler, 'node-event-listener-leak').length, 1);

  const inLoop = `declare const emitter: { addListener: (ev: string, fn: () => void) => void };
  export function attach(items: string[], fn: () => void) {
    for (const item of items) {
      emitter.addListener(item, fn);
    }
  }`;
  assert.equal(findingsFor(inLoop, 'node-event-listener-leak').length, 1);

  const inHook = `declare function useEffect(fn: () => void, deps: unknown[]): void;
  declare const window: { addEventListener: (ev: string, fn: () => void) => void };
  export function Comp(onResize: () => void) {
    useEffect(() => {
      window.addEventListener('resize', onResize);
    }, []);
  }`;
  assert.equal(findingsFor(inHook, 'node-event-listener-leak').length, 1);
  assert.match(findingsFor(inHook, 'node-event-listener-leak')[0].contextualReason ?? '', /once per mount/);

  const mismatchedCleanup = inHook.replace(
    "window.addEventListener('resize', onResize);",
    "window.addEventListener('resize', onResize); return () => { window.removeEventListener('resize', () => {}); };",
  );
  assert.equal(findingsFor(mismatchedCleanup, 'node-event-listener-leak')[0].contextualReason, undefined);
  const withDependency = inHook.replace('}, []);', '}, [onResize]);');
  assert.equal(findingsFor(withDependency, 'node-event-listener-leak')[0].contextualReason, undefined);

  const underscoreRoute = `declare const app: { get: (p: string, fn: (req: unknown, res: { write: (s: string) => void }) => void) => void };
  declare const eventBus: { on: (ev: string, fn: () => void) => void };
  app.get('/events', (_req, res) => {
    eventBus.on('update', () => res.write('ok'));
  });`;
  assert.equal(findingsFor(underscoreRoute, 'node-event-listener-leak').length, 1);
});

test('node-event-listener-leak stays quiet for req/res listeners, cleanup, or { once: true }', () => {
  const reqScoped = `export function handler(req: { on: (ev: string, fn: (c: unknown) => void) => void }, res: unknown) {
    req.on('data', () => {});
  }`;
  assert.equal(findingsFor(reqScoped, 'node-event-listener-leak').length, 0);

  const underscoreReqScoped = `export function handler(_req: { on: (ev: string, fn: () => void) => void }, _res: unknown) {
    _req.on('close', () => {});
  }`;
  assert.equal(findingsFor(underscoreReqScoped, 'node-event-listener-leak').length, 0);

  const withCleanup = `declare function useEffect(fn: () => () => void, deps: unknown[]): void;
  declare const window: {
    addEventListener: (ev: string, fn: () => void) => void;
    removeEventListener: (ev: string, fn: () => void) => void;
  };
  export function Comp(onResize: () => void) {
    useEffect(() => {
      window.addEventListener('resize', onResize);
      return () => window.removeEventListener('resize', onResize);
    }, []);
  }`;
  assert.equal(findingsFor(withCleanup, 'node-event-listener-leak').length, 0);

  const withOnce = `declare function useEffect(fn: () => void, deps: unknown[]): void;
  declare const window: { addEventListener: (ev: string, fn: () => void, opts?: { once?: boolean }) => void };
  export function Comp(onResize: () => void) {
    useEffect(() => {
      window.addEventListener('resize', onResize, { once: true });
    }, []);
  }`;
  assert.equal(findingsFor(withOnce, 'node-event-listener-leak').length, 0);

  const replacesSignalHandlers = `export function setSignalHandler(handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      process.removeAllListeners(signal);
      process.on(signal, handler);
    });
  }`;
  assert.equal(findingsFor(replacesSignalHandlers, 'node-event-listener-leak').length, 0);
  const addsSignalHandlers = `export function addSignalHandler(handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      process.on(signal, handler);
    });
  }`;
  assert.equal(findingsFor(addsSignalHandlers, 'node-event-listener-leak').length, 1);
  const clearsEveryEvent = `export function resetHandlers(handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      process.removeAllListeners();
      process.on(signal, handler);
    });
  }`;
  assert.equal(findingsFor(clearsEveryEvent, 'node-event-listener-leak').length, 0);
  const clearsOtherEmitter = `import { EventEmitter } from 'node:events';
  export function addHandlers(bus: EventEmitter, handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      bus.removeAllListeners(signal);
      process.on(signal, handler);
    });
  }`;
  assert.equal(findingsFor(clearsOtherEmitter, 'node-event-listener-leak').length, 1);
  const clearsThroughAliases = `import { EventEmitter } from 'node:events';
  export function addHandlers(emitter: EventEmitter, handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      const bus = emitter;
      const event = signal;
      bus.on(event, handler);
      emitter.removeAllListeners(signal);
    });
  }`;
  assert.equal(findingsFor(clearsThroughAliases, 'node-event-listener-leak').length, 0);
  const clearsAliasOfOtherEmitter = `import { EventEmitter } from 'node:events';
  export function addHandlers(emitter: EventEmitter, other: EventEmitter, handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      const bus = other;
      bus.on(signal, handler);
      emitter.removeAllListeners(signal);
    });
  }`;
  assert.equal(findingsFor(clearsAliasOfOtherEmitter, 'node-event-listener-leak').length, 1);
  const clearsAliasOfOtherEvent = `import { EventEmitter } from 'node:events';
  export function addHandlers(emitter: EventEmitter, handler: () => void, signals: string[]) {
    const closeEvent = 'close';
    signals.forEach((signal) => {
      emitter.on(signal, handler);
      emitter.removeAllListeners(closeEvent);
    });
  }`;
  assert.equal(findingsFor(clearsAliasOfOtherEvent, 'node-event-listener-leak').length, 1);
  const clearsOtherEvent = `export function addHandlers(handler: () => void, signals: string[]) {
    signals.forEach((signal) => {
      process.removeAllListeners('exit');
      process.on(signal, handler);
    });
  }`;
  assert.equal(findingsFor(clearsOtherEvent, 'node-event-listener-leak').length, 1);
});

test('node-event-listener-leak distinguishes a request-local parser from a shared receiver', () => {
  const source = `import makeParser from 'busboy';
  const shared = makeParser({ headers: {} });
  export function handleUpload(req: unknown, res: unknown) {
    const parser = makeParser({ headers: {} });
    parser.on('field', () => {});
    shared.on('field', () => {});
    for (const field of ['a', 'b'].filter(String)) {
      parser.on(field, () => {});
    }
  }`;
  const findings = findingsFor(source, 'node-event-listener-leak');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6, 8],
  );
});

test('node-event-listener-leak ignores emitters a handler creates and keeps to itself', () => {
  const source = `import { spawn } from 'node:child_process';
  import { EventEmitter } from 'node:events';
  declare const children: unknown[];
  export function convert(req: unknown, res: { end(body: string): void }) {
    const child = spawn('convert', ['-']);
    child.on('close', (code: number) => res.end(String(code)));
    child.stdout.on('data', () => {});
  }
  export function work(req: unknown, res: { end(body: string): void }) {
    const job = new EventEmitter();
    job.on('done', () => res.end('ok'));
    job.emit('done');
  }
  export function tracked(req: unknown, res: unknown) {
    const child = spawn('convert', ['-']);
    children.push(child);
    child.on('close', () => {});
  }
  export function returned(req: unknown, res: unknown) {
    const job = new EventEmitter();
    return job.on('done', () => {});
  }
  const sharedBus = new EventEmitter();
  class Job { bus = sharedBus; stdout = sharedBus; }
  export function subscribe(req: unknown, res: unknown) {
    const job = new Job();
    job.bus.on('done', () => {});
    job.stdout.on('data', () => {});
  }`;
  assert.deepEqual(
    findingsFor(source, 'node-event-listener-leak').map((finding) => finding.line),
    [17, 21, 27, 28],
  );
});

test('node-event-listener-leak distinguishes per-config Rollup watchers from a shared watcher', () => {
  const source = `import { watch as watchBundle } from 'rollup';
  export function bind(configs: unknown[]) {
    const shared = watchBundle({});
    for (const config of configs) {
      const watcher = watchBundle(config);
      watcher.on('event', () => {});
      shared.on('event', () => {});
    }
  }`;
  const findings = findingsFor(source, 'node-event-listener-leak');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7],
  );
});

test('node-event-listener-leak reports listeners on fresh circles retained by a persistent layer', () => {
  const source = `import Canvas from 'konva';
  declare function useEffect(fn: () => void): void;
  declare const layer: { add(circle: unknown): void };
  export function bind(items: unknown[]) {
    useEffect(() => {
      for (const item of items) {
        const circle = new Canvas.Circle();
        layer.add(circle);
        circle.on('dragmove', () => console.log(item));
      }
    });
  }`;
  const findings = findingsFor(source, 'node-event-listener-leak');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [9],
  );
});

test('node-event-listener-leak keeps findings for factories with the same names from custom modules', () => {
  const source = `import makeParser from './cached-parser.js';
  import { watch as watchBundle } from './cached-watch.js';
  import Canvas from './cached-canvas.js';
  export function handler(req: unknown, res: unknown) {
    const parser = makeParser({ headers: {} });
    parser.on('field', () => {});
    for (const config of getConfigs()) {
      const watcher = watchBundle(config);
      const circle = new Canvas.Circle();
      watcher.on('event', () => {});
      circle.on('dragmove', () => {});
    }
  }`;
  const findings = findingsFor(source, 'node-event-listener-leak');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6, 10, 11],
  );
});

test('node-event-listener-leak distinguishes fixed registration lists from repeated or mutable lists', () => {
  const setup = `export {};
    declare const emitter: { on(event: string, listener: () => void): void };
    const signals = ['start', 'stop'];`;
  const register = `signals.forEach(signal => emitter.on(signal, () => {}));`;
  const listenerFindings = (source: string, files: FileMap = {}) =>
    lint(source, files).filter((finding) => finding.ruleId === 'node-event-listener-leak');
  assert.equal(listenerFindings(`${setup}\n${register}`).length, 0);
  assert.equal(listenerFindings(`${setup}\nfor (const signal of signals) { emitter.on(signal, () => {}); }`).length, 0);
  assert.equal(listenerFindings(`${setup}\nfor (const task of getTasks()) { ${register} }`).length, 1);
  assert.equal(
    listenerFindings(`${setup}\nexport function addSignal(name: string) { signals.push(name); }\n${register}`).length,
    1,
  );
  assert.equal(listenerFindings(`${setup}\nexport { signals };\n${register}`).length, 1);

  assert.equal(
    listenerFindings(`${setup}\nexport function handler(req: unknown, res: unknown) { ${register} }`).length,
    1,
  );
  assert.equal(listenerFindings(`${setup}\n['ready'].forEach(signal => emitter.on(signal, () => {}));`).length, 0);

  const exposed = `${setup}
    signals.forEach((signal, index, list) => {
      list.push(signal);
      emitter.on(signal, () => {});
    });`;
  assert.equal(listenerFindings(exposed).length, 1);
});

test('node-event-listener-leak distinguishes a class calling its own registry method from an emitter', () => {
  const listenerFindings = (source: string) => findingsFor(source, 'node-event-listener-leak');
  const loop = `for (const name of names) { this.addListener(name, () => {}); }`;
  const ownRegistry = `export class HookHandler {
    #listeners = new Map<string, Array<() => void>>();
    addListener(name: string, listener: () => void): () => void {
      this.#listeners.set(name, [...(this.#listeners.get(name) ?? []), listener]);
      return () => this.#listeners.delete(name);
    }
    addListeners(names: string[]) { ${loop} }
  }`;
  assert.equal(listenerFindings(ownRegistry).length, 0);
  const ownRegistryViaArrow = ownRegistry.replace(loop, `names.forEach((name) => this.addListener(name, () => {}));`);
  assert.equal(listenerFindings(ownRegistryViaArrow).length, 0);

  const emitterSubclass = `import { EventEmitter } from 'node:events';
  export class Bus extends EventEmitter {
    override addListener(name: string, listener: () => void) { return super.addListener(name, listener); }
    addListeners(names: string[]) { ${loop} }
  }`;
  assert.equal(listenerFindings(emitterSubclass).length, 1);

  const inheritedOnly = `declare class Emitter { addListener(name: string, listener: () => void): void }
  export class Bus extends Emitter { addListeners(names: string[]) { ${loop} } }`;
  assert.equal(listenerFindings(inheritedOnly).length, 1);

  const staticMismatch = `export class Registry {
    static addListener(name: string, listener: () => void) {}
    declare addListener: (name: string, listener: () => void) => void;
    addListeners(names: string[]) { ${loop} }
  }`;
  assert.equal(listenerFindings(staticMismatch).length, 1);

  const fieldEmitter = `declare const emitter: { addListener(name: string, listener: () => void): void };
  export class Registry {
    emitter = emitter;
    addListener(name: string, listener: () => void) {}
    addListeners(names: string[]) { for (const name of names) { this.emitter.addListener(name, () => {}); } }
  }`;
  assert.equal(listenerFindings(fieldEmitter).length, 1);
});

test('node-event-listener-leak keeps findings when a sibling script can mutate a global list', () => {
  const setup = `declare const emitter: { on(event: string, listener: () => void): void };`;
  const list = `const signals = ['start', 'stop'];`;
  const register = `signals.forEach(signal => emitter.on(signal, () => {}));`;
  const scripts = { 'package.json': '{"type":"commonjs"}', 'add-signal.ts': 'signals.push("ready");' };
  const listenerFindings = (source: string) =>
    lint(source, scripts).filter((finding) => finding.ruleId === 'node-event-listener-leak');
  assert.equal(listenerFindings(`${setup} ${list} ${register}`).length, 1);
  assert.equal(listenerFindings(`${setup} { ${list} ${register} }`).length, 0);
});

test('node-event-listener-leak ignores lifecycle hooks cleaned up by a sibling unmount hook in the same composable', () => {
  const source = `declare function onMounted(fn: () => void): void;
  declare function onBeforeUnmount(fn: () => void): void;
  declare const scroller: { addEventListener(e: string, fn: () => void): void; removeEventListener(e: string, fn: () => void): void };
  export function useScroller() {
    const onScroll = () => {};
    onMounted(() => {
      scroller.addEventListener('scroll', onScroll);
    });
    onBeforeUnmount(() => {
      scroller.removeEventListener("scroll", onScroll);
    });
  }`;
  assert.equal(lint(source).filter((finding) => finding.ruleId === 'node-event-listener-leak').length, 0);
  assert.equal(findingsFor(source.replace('"scroll"', '"resize"'), 'node-event-listener-leak').length, 1);

  const unrelatedCleanup = `declare function onMounted(fn: () => void): void;
  declare function onBeforeUnmount(fn: () => void): void;
  declare const scroller: { addEventListener(e: string, fn: () => void): void; removeEventListener(e: string, fn: () => void): void };
  declare const other: { removeEventListener(e: string, fn: () => void): void };
  export function useScroller() {
    const onScroll = () => {};
    onMounted(() => {
      scroller.addEventListener('scroll', onScroll);
    });
    onBeforeUnmount(() => {
      other.removeEventListener('resize', onScroll);
    });
  }`;
  assert.equal(lint(unrelatedCleanup).filter((finding) => finding.ruleId === 'node-event-listener-leak').length, 1);
});

test('node-event-listener-leak recognizes a registry forwarding its caller-supplied batch', () => {
  const source = `type Callback = () => void;
  type Entry = Callback | { callback: Callback; name: string };
  declare const shared: { addListener(name: string, callback: Callback): void };
  declare const backlog: Callback[];
  class ListenerStore {
    entries: { event: string; key: string | Callback; callback: Callback }[] = [];
    removeListener(event: string, key: string | Callback) {
      const index = this.entries.findIndex(entry => entry.event === event && entry.key === key);
      if (index >= 0) this.entries.splice(index, 1);
    }
  }
  class Registry extends ListenerStore {
    addListener(event: string, callback: Callback, name?: string) {
      this.entries.push({ event, key: name || callback, callback });
      return () => { this.removeListener(event, name || callback); };
    }
    addListeners(batch: Record<string, Entry | Entry[]> & { fixed: Callback[] }, requestedEvents = ['close', 'close']) {
      for (const event of Object.keys(batch)) {
        const value = batch[event];
        const entries = Array.isArray(value) ? value : [value];
        for (const entry of entries) {
          if (typeof entry === 'function') this.addListener(event, entry);
          else this.addListener(event, entry.callback, entry.name);
          this.addListener(event, () => console.log(event));
          shared.addListener(event, () => console.log(event));
          if (typeof entry === 'function') this.addListener('constant', entry);
        }
      }
      for (const entry of backlog) this.addListener('global', entry);
      for (const attempt of backlog) {
        for (const entry of batch.fixed) this.addListener('repeat', entry);
      }
      for (const event of requestedEvents) {
        const group = batch[event];
        if (!Array.isArray(group)) continue;
        for (const entry of group) {
          if (typeof entry === 'function') this.addListener(event, entry);
        }
      }
    }
    attach(callbacks: Callback[]) {
      for (const entry of callbacks) this.addListener('ordinary', entry);
    }
  }
  class Inherited extends Registry {
    addListeners(batch: Record<string, Callback[]>) {
      for (const entry of batch.fixed) this.addListener('inherited', entry);
    }
  }
  class WrongDisposer extends ListenerStore {
    addListener(event: string, callback: Callback) {
      this.entries.push({ event, key: callback, callback });
      return () => this.removeListener('different', callback);
    }
    addListeners(batch: Callback[]) {
      for (const entry of batch) this.addListener('wrong', entry);
    }
  }`;
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map((finding) => finding.line),
    [24, 25, 26, 29, 31, 37, 42, 47, 56],
  );
});

// --- 6. json-stringify-in-loop -------------------------------------------------------------------

function assertStringifyReports(source: string) {
  const expectedLines = source.split('\n').flatMap((line, index) => (line.endsWith('// report') ? [index + 1] : []));
  const reportedLines = findingsFor(source, 'json-stringify-in-loop').map(({ line }) => line);
  assert.deepEqual(reportedLines, expectedLines);
}

test('json-stringify-in-loop distinguishes individual records from repeated payloads and clones', () => {
  const source = `export function encode(rows: { data: object }[], settings: object) {
    for (const row of rows) {
      const key = hash(JSON.stringify(row));
      const summary = "item: " + JSON.stringify(row.data);
      const output = { payload: JSON.stringify(transform(row.data)) };
      const repeated = { payload: JSON.stringify(settings) };
      const copy = JSON.parse(JSON.stringify(row.data));
      const custom = hash(JSON.stringify(row, replacer));
      const file = transform(row);
      fsWriteFile(key, JSON.stringify(file, null, 2));
    }
  }`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map((finding) => Boolean(finding.contextualReason)),
    [true, true, true, false, false, false, true],
  );
});

test('json-stringify-in-loop keeps custom replacers and clones visible in row output', () => {
  const source = `export function emit(rows: object[], res: { write: (line: string) => void }) {
    const replacer = (key: string, value: unknown) => key === 'token' ? null : value;
    for (const row of rows) {
      res.write(JSON.stringify(row));
      res.write(JSON.stringify(row, null, 2));
      res.write(JSON.stringify(row, undefined, 2));
      res.write(JSON.stringify(row, replacer));
      const line = JSON.stringify(row, replacer);
      res.write(line);
      res.write(JSON.parse(JSON.stringify(row)));
    }
  }`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map(({ line, contextualReason }) => [line, !!contextualReason]),
    [
      [7, false],
      [8, false],
      [10, false],
    ],
  );
});

test('json-stringify-in-loop resolves local nullish replacers without trusting mutable or shadowed names', () => {
  const source = `export function emit(rows: object[], res: {write: (text: string) => void}, replacer: (key: string, value: unknown) => unknown) {
    const omitted = undefined;
    const alias = omitted;
    const absent = null;
    const custom = replacer;
    let changed: typeof custom | undefined = omitted;
    changed = custom;
    for (const row of rows) {
      res.write(JSON.stringify(row, omitted));
      res.write(JSON.stringify(row, alias));
      res.write(JSON.stringify(row, absent));
      res.write(JSON.stringify(row, custom)); // report
      res.write(JSON.stringify(row, changed)); // report
      { const undefined = custom; res.write(JSON.stringify(row, undefined)); } // report
    }
  }`;
  assertStringifyReports(source);
});

test('json-stringify-in-loop checks intervening writes before trusting a per-cell initializer', () => {
  const source = `export function encode(fields: string[], row: Record<string, unknown>, shared: unknown, reset: boolean) {
    for (const field of fields) {
      let value = row[field];
      value = shared;
      value = JSON.stringify(value);
    }
  }`;
  const reports = (input: string) =>
    findingsFor(input, 'json-stringify-in-loop').map((finding) => !!finding.contextualReason);
  assert.deepEqual(reports(source), [false]);
  assert.deepEqual(reports(source.replace('value = shared;', 'if (reset) value = shared;')), [false]);
  assert.deepEqual(reports(source.replace('value = shared;', '{ let value; value = shared; }')), [true]);
  assert.deepEqual(reports(source.replace('value = shared;', 'inspect(value);')), [true]);
});

test('json-stringify-in-loop recognizes per-cell encoding and per-record commands', () => {
  const source = `export function encode(fields: string[], row: Record<string, unknown>, body: Record<string, string>, shared: string) {
    for (const field of fields) {
      let value = row[field];
      value = JSON.stringify(value);
      const commands = [{ command: "print", language: languageOf(field) }];
      body['commands'] = JSON.stringify(commands);
      const constant = [{ command: "print", language: shared }];
      body['fixed'] = JSON.stringify(constant);
    }
  }`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map((finding) => Boolean(finding.contextualReason)),
    [true, true, false],
  );
});

test('json-stringify-in-loop keeps shared inputs firm when rewriting an indexed field', () => {
  const source = `export function redact(fields: string[], data: Record<string,string>, shared: string) {
    for (const key of fields) {
      const raw = String(data[key] ?? '');
      const parsed = parse(raw);
      data[key] = JSON.stringify(redactLeaves(parsed), null, 2);
      data[key] = JSON.stringify(redactLeaves(shared));
      data[key] = JSON.stringify(redactLeaves(data[key] ?? shared));
      data[key] = JSON.stringify(redactLeaves(parsed), replacer);
    }
  }`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map((finding) => Boolean(finding.contextualReason)),
    [true, false, false, false],
  );
});

test('json-stringify-in-loop keeps conditional helper results visible for indexed updates', () => {
  const source = `export function encode(keys: string[], data: Record<string,string>, choose: boolean, shared: string) {
    const cached = (_key: string) => shared;
    for (const key of keys) {
      data[key] = JSON.stringify(choose ? cached(key) : cached(data[key]));
      const selected = choose ? cached(key) : data[key];
      data[key] = JSON.stringify(selected);
      data[key] = JSON.stringify(choose ? data[key] : cached(key));
      data[key] = JSON.stringify(choose ? data[key] : key);
    }
  }`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map((finding) => Boolean(finding.contextualReason)),
    [false, false, false, true],
  );
});

test('json-stringify-in-loop checks both branches feeding a nested migration accumulator', () => {
  const source = `export function backfill(rows: any[], shared: any) {
    for (const row of rows) {
      const config = (typeof row.config === 'string' ? parse(row.config) : row.config) ?? {};
      const entries = [];
      for (const option of config.options ?? []) entries.push(convert(option));
      db.update({ options: JSON.stringify(entries) });
    }
  }`;
  const contexts = (code: string) =>
    findingsFor(code, 'json-stringify-in-loop', {}, 'db/migrations/options.ts').map((finding) =>
      Boolean(finding.contextualReason),
    );
  assert.deepEqual(contexts(source), [true]);
  assert.deepEqual(contexts(source.replace('parse(row.config)', 'parse(shared)')), [false]);
  assert.deepEqual(contexts(source.replace('parse(row.config)', 'cached(row.config)')), [false]);
  assert.deepEqual(contexts(source.replace('const config', 'const parse = (_: string) => shared; const config')), [
    false,
  ]);
  assert.deepEqual(
    contexts(source.replace('parse(row.config) : row.config', 'cached(row.config) : cached(row.config)')),
    [false],
  );
  assert.deepEqual(contexts(source.replace(': row.config', ': shared')), [false]);
});

test('json-stringify-in-loop keeps invariant migration updates visible', () => {
  const source = `export function backfill(rows: object[], settings: object) {
    for (const row of rows) {
      const entries = [];
      entries.push(row);
      let local;
      local = settings;
      db.update({ shared: JSON.stringify(local), replaced: JSON.stringify(entries, replacer) });
      let parsed;
      parsed = parseRow(row);
      db.update({ parsed: JSON.stringify(parsed) });
      db.update({ payload: JSON.stringify(entries), settings: JSON.stringify(settings) });
    }
  }`;
  const contexts = (path: string) =>
    findingsFor(source, 'json-stringify-in-loop', {}, path).map((finding) => Boolean(finding.contextualReason));
  assert.deepEqual(contexts('db/migrations/backfill.ts'), [false, false, true, true, false]);
  assert.deepEqual(contexts('service.ts'), [false, false, false, false, false]);
});

test('json-stringify-in-loop flags JSON.stringify inside statement and array loops', () => {
  const forLoop = `export function logAll(items: unknown[], log: (s: string) => void) {
    for (const item of items) {
      log(JSON.stringify(item));
    }
  }`;
  assert.equal(findingsFor(forLoop, 'json-stringify-in-loop').length, 1);

  const mapLoop = `export function serializeAll(items: unknown[], settings: unknown) {
    return items.map(() => (JSON)['stringify'](settings));
  }`;
  assert.equal(lint(mapLoop).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 1);
});

test('json-stringify-in-loop reports a seed script as contextual and a request module as firm', () => {
  const source = `export function logSummary(teams: { counts: object }[], summary: object, log: (s: string) => void) {
  for (const team of teams) {
    log(JSON.stringify(summary));
  }
}`;
  const seed = findingsFor(source, 'json-stringify-in-loop', {}, 'prisma/seed/analytics-seed.ts');
  assert.equal(seed.length, 1);
  assert.match(seed[0].contextualReason ?? '', /seed or demo-data setup/);
  const request = findingsFor(source, 'json-stringify-in-loop', {}, 'src/summary.ts');
  assert.equal(request.length, 1);
  assert.equal(request[0].contextualReason, undefined);
});

test('json-stringify-in-loop ignores per-item mapping, push and write output', () => {
  const source = `export function serializeLabels(
    items: { label: string }[],
    writer: { write: (output: string) => void },
  ) {
    const lines = items.map(({ label }, index) => JSON.stringify({ label, index }));
    for (const { label } of items) {
      lines.push(JSON.stringify(label));
      writer.write(JSON.stringify(label) + '\\n');
    }
    return lines;
  }`;
  assert.equal(lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 0);
});

test('json-stringify-in-loop ignores each item written to a store or queue but keeps an invariant value', () => {
  const source = `declare const redis: { set(key: string, value: string): Promise<unknown> };
declare const queue: { add(name: string, payload: string): Promise<unknown> };
export async function cacheRows(rows: { id: string; name: string }[]) {
  for (const row of rows) {
    await redis.set(\`row:\${row.id}\`, JSON.stringify(row));
  }
}
export async function enqueue(jobs: { id: string }[]) {
  for (const job of jobs) await queue.add('job', JSON.stringify(job));
}
export function storeAll(items: { id: string }[], storage: { setItem(key: string, value: string): void }) {
  items.forEach((item) => storage.setItem(item.id, JSON.stringify(item)));
}
export async function cacheConfig(rows: { id: string }[], config: object) {
  for (const row of rows) await redis.set(row.id, JSON.stringify(config));
}`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map(({ line }) => line),
    [15],
  );
});

test('json-stringify-in-loop distinguishes per-request GraphQL variables from repeated serialization', () => {
  const source = `
import { createGqlRequest, createTeamRequest, auditRequest, rememberRequest } from './requests.js';
declare const requests: readonly { name: string; content: unknown }[];
declare const commonRequest: object;
declare const overrides: { request: string };
async function sync() {
  for (const request of requests) {
    await createGqlRequest(request.name, JSON.stringify(request));
    await createTeamRequest({ request: JSON.stringify(request), title: request.name })();
    await createGqlRequest(request.name, JSON.stringify(commonRequest));
    await rememberRequest(request.name, JSON.stringify(request));
    await auditRequest(request.name, JSON.stringify(request));
    await createTeamRequest({ request: JSON.stringify(request), title: request.name, ...overrides })();
  }
}`;
  const files: FileMap = {
    'requests.ts': `
import { runMutation } from './transport.js';
declare const document: unknown;
export const createGqlRequest = (title: string, request: string) => runMutation(document, { title, request })();
export const createTeamRequest = (data: { request: string; title: string }) => runMutation(document, { data });
declare const memory: { mutation(title: string, request: string): Promise<void> };
export const rememberRequest = (title: string, request: string) => memory.mutation(title, request);
export const auditRequest = (title: string, request: string) => {
  memory.mutation(title, request);
  return runMutation(document, { title, request })();
};`,
    'transport.ts': `
import type { Client } from '@urql/core';
import { ref } from 'vue';
import { tryCatch } from 'fp-ts/TaskEither';
const client = ref<Client>();
export const runMutation = (document: unknown, variables: object) => tryCatch(async () => {
  return client.value!.mutation(document, variables).toPromise();
}, (error) => error);`,
  };
  assert.deepEqual(
    lint(source, files)
      .filter(({ ruleId }) => ruleId === 'json-stringify-in-loop')
      .map(({ line }) => line),
    [10, 11, 12, 13],
  );
});

test('json-stringify-in-loop requires both selected branches to supply a per-item value', () => {
  const source = `
declare const rows: { first: unknown; second: unknown }[];
declare const useFirst: boolean;
declare const fallback: object;
declare function buildExample(value: unknown): object;
const output: Record<number, { body: string }> = {};
const growing: unknown[] = [];
for (const [key, row] of rows.entries()) {
  let body = '';
  const selected = useFirst ? row.first : row.second;
  body = typeof selected === 'string' ? selected : JSON.stringify(selected);
  output[key] = { body: body };
}
for (const [key, row] of rows.entries()) {
  let body = '';
  let selected: object;
  if (useFirst) {
    selected = { value: row.first };
  } else {
    selected = { value: row.second };
  }
  if (selected !== undefined) {
    body = typeof selected === 'string' ? selected : JSON.stringify(selected);
  }
  output[key] = { body: body };
}
for (const [key, row] of rows.entries()) {
  let body = '';
  const selected = useFirst ? row.first : fallback;
  body = typeof selected === 'string' ? selected : JSON.stringify(selected); // report
  output[key] = { body: body };
}
for (const [key, row] of rows.entries()) {
  let body = '';
  let selected: object;
  if (useFirst) {
    selected = buildExample(row.first);
  } else {
    selected = fallback;
  }
  if (selected !== undefined) {
    body = typeof selected === 'string' ? selected : JSON.stringify(selected); // report
  }
  output[key] = { body: body };
}
for (const [key, row] of rows.entries()) {
  let body = '';
  growing.push(row);
  const selected = useFirst ? growing : fallback;
  body = JSON.stringify(selected); // report
  output[key] = { body: body };
}`;
  assertStringifyReports(source);
});

const stringifyRows = 'declare const rows: { value: string; other: string }[], choose: boolean;';

test('json-stringify-in-loop follows each arm of an immutable example through the response aliases', () => {
  const source = `
    function responseBodies(
      responses: Record<string, { content: { examples: Record<string, { value: object }> } }>,
      shared: object,
    ) {
      const output: Record<string, { body: string }> = {};
      for (const [name, entry] of Object.entries(responses)) {
        const response = entry;
        const media = response.content;
        const firstExample = media.examples[Object.keys(media.examples)[0]];
        const example = firstExample && 'value' in firstExample ? firstExample.value : firstExample;
        let responseBody = '';
        try { responseBody = typeof example === 'string' ? example : JSON.stringify(example, null, 2); }
        catch { responseBody = ''; }
        output[name] = { body: responseBody };
        const mixed = firstExample && 'value' in firstExample ? firstExample.value : shared;
        let mixedBody = '';
        try { mixedBody = JSON.stringify(mixed); } catch { mixedBody = ''; } // report
        output[name] = { body: mixedBody };
      }
      return output;
    }`;
  assertStringifyReports(source);
});

test('json-stringify-in-loop recognizes sorted item tuples without hiding shared buffers', () => {
  const source = `
    export function verify(
      { email, members }: { email: any; members: any },
      rows: { id: string; address: string; name?: string }[],
      shared: string[],
    ) {
      const stored = rows.map(row => JSON.stringify([row.id, row.address, row.name ?? null])).sort();
      const intended = members.map(member =>
        JSON.stringify([email.id, member.id, member.address, member.name ?? null]) // note
      ).sort();
      const repeated = rows.map(() => JSON.stringify([shared[0], shared[1]])).sort(); // report
      const growing = rows.map(row => JSON.stringify([...shared, row.id])).sort(); // report
      const nested = rows.map(row => JSON.stringify([row.id, shared])).sort(); // report
      return JSON.stringify(stored) === JSON.stringify(intended) && !!repeated.length && !!growing.length && !!nested.length;
    }`;
  const findings = findingsFor(source, 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    source
      .split('\n')
      .flatMap((line, index) =>
        line.endsWith('// note') ? [[index + 1, true]] : line.endsWith('// report') ? [[index + 1, false]] : [],
      ),
  );
});

test('json-stringify-in-loop recognizes fresh frames in streamed event output', () => {
  const source = [
    'async function stream(events: AsyncIterable<any>, res: { write(value: string): void }, shared: object[]) {',
    '  for await (const event of events) {',
    '    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: event.text } }] })}\\n\\n`);',
    '    res.write(`data: ${JSON.stringify({ choices: [{ delta: { tool_calls: [{ type: "function", function: {',
    '      name: event.toolName, arguments: JSON.stringify(event.input) // report',
    '    } }] } }] })}\\n\\n`);',
    '    res.write(`data: ${JSON.stringify({ choices: [{ finish_reason: event.finishReason }] })}\\n\\n`);',
    '    res.write(`data: ${JSON.stringify({ error: `LLM error: ${event.error}` })}\\n\\n`);',
    '    res.write(`data: ${JSON.stringify({ choices: [{ event: event.text, shared }] })}\\n\\n`); // report',
    '    res.write(`data: ${JSON.stringify({ choices: [...shared, { event: event.text }] })}\\n\\n`); // report',
    '    res.write(`data: ${JSON.stringify({ choices: [{ event: collect(event.text) }] })}\\n\\n`); // report',
    '    res.write(`data: ${JSON.stringify({ choices: [{ event: event.text }] }, replacer)}\\n\\n`); // report',
    '    res.write(`data: ${JSON.stringify({ choices: [{ shared }] })}\\n\\n`); // report',
    '  }',
    '}',
  ].join('\n');
  assertStringifyReports(source);
});

test('json-stringify-in-loop allows cheap fallbacks only for proven item outputs', () => {
  const source = [
    'declare const rows: { id: string; fields?: object; payload: { args?: object } }[];',
    'declare const jobs: { data?: object }[];',
    'declare const shared: object | null, left: Record<string, object>, right: Record<string, object>;',
    'declare function cached(id: string): object | null;',
    'declare function audit(value: string): void;',
    'const growing: object[] = [];',
    'const output: string[] = [];',
    'const descriptions = rows.map(row => `Fields: ${JSON.stringify(row.fields ?? "N/A")}`).join("\\n");',
    'const approvals = rows.map(({ payload }) => ({ arguments: JSON.stringify(payload.args ?? {}) }));',
    'const messages = jobs.map((job, index) => {',
    '  const id = String(index);',
    '  return { id, body: JSON.stringify(job.data || {}) };',
    '});',
    'const repeat = jobs.map(job => ({ body: JSON.stringify(job.data || shared) })); // report',
    'const opaque = jobs.map((job, index) => ({ body: JSON.stringify(cached(String(index)) || {}) })); // report',
    'const conditional = jobs.map(job => ({ body: JSON.stringify(job.data && {}) })); // report',
    'const formatted = rows.map(row => JSON.stringify({ title: row.id ?? "", fields: row.fields ?? {} })).join(",");',
    'for (const key of Object.keys(left)) {',
    '  const first = left[key], second = right[key];',
    '  if (JSON.stringify(first ?? null) !== JSON.stringify(second ?? null)) break;',
    '}',
    'for (const row of rows) {',
    '  growing.push(row);',
    '  output.push(JSON.stringify(row.fields ?? null));',
    '  output.push(JSON.stringify(row.fields ?? []));',
    '  output.push(JSON.stringify(row.fields ?? shared)); // report',
    '  output.push(JSON.stringify(row.fields ?? [...growing])); // report',
    '  output.push(JSON.stringify(row.fields ?? { fallback: cached(row.id) })); // report',
    '  output.push(JSON.stringify(cached(row.id) ?? null)); // report',
    '  output.push(JSON.stringify(shared ?? row.fields)); // report',
    '  audit(JSON.stringify(row.fields ?? null)); // report',
    '}',
  ].join('\n');
  assertStringifyReports(source);
});

test('json-stringify-in-loop keeps opaque fallback and receiver-only results reported', () => {
  const source = `
    declare const inputs: { options?: object }[], shared: object;
    declare const lookup: { child(index: number): object };
    const cached = (_options: object) => shared;
    declare function project(value: object): object;
    const rows = inputs.map((input) => ({ ...input, cached }));
    const output: string[] = [];
    for (const [index, row] of rows.entries()) {
      const fallback = row.options || {};
      const previous = cached(row.options ?? {});
      const current = cached(project(fallback));
      if (JSON.stringify(previous) // report
        !== JSON.stringify(current)) break; // report
      output.push(JSON.stringify(row.cached(row.options ?? {}))); // report
      output.push(JSON.stringify(row.cached(fallback))); // report
      output.push(JSON.stringify(lookup.child(index)));
      output.push(JSON.stringify(row.options ?? {}));
      output.push(JSON.stringify(fallback));
    }`;
  assertStringifyReports(source);
});

test('json-stringify-in-loop recognizes a bounded prefix of each job title', () => {
  const source = [
    'declare const jobs: { title: string; status: string; custom: { replace(pattern: RegExp, value: string): string } }[];',
    'declare const fixedJobs: { title: "<" }[];',
    'const maxTitleLength = 80, shared: string = "fixed";',
    'declare const dynamicPattern: RegExp;',
    'const cached = (_value: string) => shared;',
    'const summaries = jobs.map(job => {',
    '  const title = job.title.replace(/[<>]/g, "").slice(0, maxTitleLength);',
    '  return `${JSON.stringify(title)} (${job.status})`;',
    '}).join(", ");',
    'jobs.map(job => JSON.stringify(job.custom.replace(/[<>]/g, "").slice(0, maxTitleLength))); // report',
    'jobs.map(job => JSON.stringify((job.custom as unknown as string).replace(/[<>]/g, "").slice(0, maxTitleLength))); // report',
    'jobs.map(() => JSON.stringify(shared.replace(/[<>]/g, "").slice(0, maxTitleLength))); // report',
    'fixedJobs.map(job => JSON.stringify(job.title.replace(/[<>]/g, "").slice(0, maxTitleLength))); // report',
    'jobs.map(job => JSON.stringify(job.title.replace(/[<>]/g, "").slice(0, 0))); // report',
    'jobs.map(job => JSON.stringify(job.title.replace(/.*/gs, "").slice(0, maxTitleLength))); // report',
    'jobs.map(job => JSON.stringify(job.title.replace(dynamicPattern, "").slice(0, maxTitleLength))); // report',
    'jobs.map(job => JSON.stringify(cached(job.title.replace(/[<>]/g, "").slice(0, maxTitleLength)))); // report',
  ].join('\n');
  assertStringifyReports(source);
});

for (const [description, source] of [
  [
    'keeps shared results, destructured fields and overwritten values visible',
    `
    ${stringifyRows}
    const shared = { value: 'fixed' };
    const cached = (_input: string) => shared;
    const output: Record<number, { body: string }> = {};
    for (const [key, row] of rows.entries()) {
      const selected = choose ? cached(row.value) : cached(row.other);
      output[key] = { body: JSON.stringify(selected) }; // report
      const { stable } = choose ? { stable: shared, changing: row.value } : { stable: shared, changing: row.other };
      output[key] = { body: JSON.stringify(stable) }; // report
      let overwritten: { value: string };
      if (choose) overwritten = { value: row.value };
      else overwritten = { value: row.other };
      if ((overwritten.value = 'fixed')) {
        output[key] = { body: JSON.stringify(overwritten) }; // report
      }
    }`,
  ],
  [
    'recognizes executed GraphQL requests with field values and fresh request bodies',
    `
    import type { Client } from '@urql/core';
    import { ref } from 'vue';
    import { pipe } from 'fp-ts/function';
    import * as TE from 'fp-ts/TaskEither';
    const client = ref<Client>();
    ${stringifyRows}
    declare const document: unknown;
    declare const common: object;
    const run = (variables: object) => pipe(TE.tryCatch(async () =>
      client.value!.mutation(document, variables).toPromise(), (error) => error), TE.chainEitherK((value) => value));
    const lazy = (value: string) => () => client.value!.mutation(document, { value }).toPromise();
    for (const row of rows) {
      await client.value!.query(document, { payload: JSON.stringify({ value: row.value }) }).toPromise();
      await client.value!.mutation(document, { payload: JSON.stringify(choose ? row.value : row.other) }).toPromise();
      await client.value!.mutation(document, { payload: JSON.stringify(choose ? row.value : common) }).toPromise(); // report
      await client.value!.mutation(document, { payload: JSON.stringify({ value: common }) }).toPromise(); // report
      client.value!.mutation(document, { payload: JSON.stringify(row.value) }); // report
      await client.value!.mutation(document, JSON.stringify(row.value)).toPromise(); // report
      lazy(JSON.stringify(row.value)); // report
      await lazy(JSON.stringify(row.value))();
      await pipe(run({ payload: JSON.stringify({ value: row.value }) }), TE.match(() => null, (value) => value))();
      run({ payload: JSON.stringify(row.value) }); // report
      await fetch('/endpoint', { body: JSON.stringify({ value: row.value, enabled: true }) });
    }`,
  ],
]) {
  test(`json-stringify-in-loop ${description}`, () => assertStringifyReports(source));
}

test('json-stringify-in-loop ignores a per-row value bound as a query parameter but keeps a loop-invariant one', () => {
  const perRow = `export async function record(
    rows: { line: number }[],
    manager: { query: (sql: string, parameters: unknown[]) => Promise<void> },
    validate: (row: object) => string,
  ) {
    for (const row of rows) {
      const outcome = validate(row);
      if (outcome !== 'ok') await manager.query('INSERT INTO errs (row_no, message) VALUES ($1,$2::jsonb)', [row.line, JSON.stringify(outcome)]);
    }
  }`;
  assert.equal(lint(perRow).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 0);

  const wrapped = `export async function record(
    rows: { line: number }[],
    manager: { query: (sql: string, parameters: unknown[]) => Promise<void> },
  ) {
    for (const row of rows) {
      await manager.query('INSERT INTO errs (message) VALUES ($1)', [JSON.stringify(row) as string]);
      await manager.query('INSERT INTO errs (message) VALUES ($1)', ([JSON.stringify(row)] as string[]));
    }
  }`;
  assert.equal(lint(wrapped).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 0);

  const invariant = `export async function record(
    rows: { line: number }[],
    settings: object,
    manager: { query: (sql: string, parameters: unknown[]) => Promise<void> },
  ) {
    for (const row of rows) await manager.query('INSERT INTO errs (row_no, message) VALUES ($1,$2::jsonb)', [row.line, JSON.stringify(settings)]);
  }`;
  assert.equal(lint(invariant).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 1);
});

test('json-stringify-in-loop keeps console serialization that produces each distinct line', () => {
  const source = `
    async function summarize(items: { value: number }[], extra: object, verify: (item: object) => Promise<string>) {
      for (const item of items) {
        console.log(\`item: \${JSON.stringify(item)}\`);
        const verified = await verify(item);
        const encoded = JSON.stringify(verified);
        console.info(encoded);
        console.log(\`context: \${JSON.stringify(extra)}\`);
      }
    }
    function custom(console: { log(value: string): void }, items: number[]) {
      for (const item of items) console.log(JSON.stringify(item));
    }
  `;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map(({ line }) => line),
    [8, 12],
  );
});

test('json-stringify-in-loop ignores per-item object/conditional mapping while flagging invariant fields', () => {
  const perItem = `export function formatLogs(logs: { headers: unknown; body: unknown }[]) {
    return logs.map((log) => ({
      headers: JSON.stringify(log.headers),
      body: log.body ? JSON.stringify(log.body) : null,
    }));
  }`;
  assert.equal(lint(perItem).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 0);

  const invariant = `export function attachShared(items: { id: string }[], shared: object) {
    return items.map((item) => ({
      id: item.id,
      meta: JSON.stringify(shared),
    }));
  }`;
  assert.equal(lint(invariant).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 1);
});

test('json-stringify-in-loop recognizes per-item output records and global fetch bodies', () => {
  const perItem = `
    async function send(items: { data: object }[], shared: object,
      validate: (input: { payload: string }) => Promise<number>, transform: (payload: string) => Promise<number>,
      log: (payload: string) => void) {
      const output = [];
      for (const item of items) {
        const row = { data: item.data ? JSON.stringify(item.data) : null };
        output.push(row);
        const result = await validate({ payload: JSON.stringify(item.data) });
        const transformed = await transform(JSON.stringify(item.data));
        await fetch('/endpoint', { method: 'POST', body: JSON.stringify(item.data) });
        await fetch('/endpoint', { method: 'POST', body: JSON.stringify(shared) });
        await fetch('/endpoint', { method: 'POST', body: JSON.stringify(item.data), ...shared });
        log(JSON.stringify(item.data));
      }
      return output;
    }
    function shadowed(fetch: (url: string, options: { body: string }) => void, items: object[]) {
      for (const item of items) fetch('/endpoint', { body: JSON.stringify(item) });
    }
  `;
  assert.deepEqual(
    lint(perItem)
      .filter(({ ruleId }) => ruleId === 'json-stringify-in-loop')
      .map(({ line }) => line),
    [9, 10, 12, 13, 14, 19],
  );
});

test('new stringify outputs only exempt a direct iteration binding or static member', () => {
  const source = `
export async function send(items: { id: number }[]) {
  const history: { id: number }[] = [];
  const state = { count: 0 };
  const output: Array<{ body: string }> = [];
  const writer = { write: (record: { body: string }) => record };
  const transform = (item: { id: number }) => item;
  for (const item of items) {
    history.push(item);
    state.count++;
    await fetch('/endpoint', { body: JSON.stringify({ item, history }) });
    output.push({ body: JSON.stringify({ item, state }) });
    const saved = { body: JSON.stringify({ item, history }) };
    output.push(saved);
    const alias = item;
    await fetch('/endpoint', { body: JSON.stringify(alias) });
    writer.write({ body: JSON.stringify(transform(item)) });
    await fetch('/endpoint', { body: JSON.stringify(item) });
    output.push({ body: JSON.stringify(item.id) });
    const direct = { body: JSON.stringify(item['id']) };
    output.push(direct);
  }
}
`;
  assert.deepEqual(
    findingsFor(source, 'json-stringify-in-loop').map(({ line }) => line),
    [11, 12, 13, 16, 17],
  );
});

test('json-stringify-in-loop only skips verified diagnostics before an escaping throw', () => {
  const source = `
    function process(items: string[], logContext: object, parse: (value: string) => void) {
      let combined: string[] = [];
      const output: { data: string }[] = [];
      for (const item of items) {
        if (!item) {
          console.warn({ data: JSON.stringify(logContext) });
          throw new Error('Invalid input');
        }
        if (item === 'stop') {
          parse(JSON.stringify(item));
          throw new Error('Rejected input');
        }
        combined = [...combined, item];
        output.push({ data: JSON.stringify(combined) });
        try {
          console.warn({ data: JSON.stringify(logContext) });
          throw new Error('Caught here');
        } catch {}
      }
      return output;
    }
  `;
  assert.deepEqual(
    lint(source)
      .filter(({ ruleId }) => ruleId === 'json-stringify-in-loop')
      .map(({ line }) => line),
    [11, 15, 17],
  );
});

test('json-stringify-in-loop leaves locally shadowed JSON implementations alone', () => {
  const source = `export function recordLabels(JSON: { stringify: (value: string) => void }, labels: string[]) {
    for (const label of labels) JSON.stringify(label);
  }`;
  assert.equal(lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop').length, 0);
});

test('json-stringify-in-loop follows immutable item aliases while reporting aliases of invariant values', () => {
  const source = `export function serialize(items: string[], settings: object) {
    const lines: string[] = [];
    for (const item of items) {
      const itemAlias = item;
      const output = itemAlias;
      const shared = settings;
      lines.push(JSON.stringify({ output }));
      lines.push(JSON.stringify(shared));
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [8],
  );
});

test('json-stringify-in-loop reports invariant classic for initializers and allows mutable counters', () => {
  const source = `export function serialize(length: number, settings: object) {
    const lines: string[] = [];
    let index = 0;
    for (const shared = settings; index < length; index += 1) {
      lines.push(JSON.stringify(shared));
    }
    for (let counter = 0; counter < length; counter += 1) {
      lines.push(JSON.stringify(counter));
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5],
  );
});

test('json-stringify-in-loop distinguishes one-time initializers from repeated inner and body work', () => {
  const source = `export function serialize(count: number, settings: object, consume: (value: unknown) => void) {
    for (let index = JSON['stringify'](settings).length; index < count; index += 1) consume(index);
    for (let outer = 0; outer < count; outer += 1) {
      for (let inner = JSON['stringify'](settings).length; inner < count; inner += 1) consume(inner);
      consume(JSON['stringify'](settings));
    }
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [4, 5],
  );
});

test('json-stringify-in-loop follows assigned items and per-item object aliases', () => {
  const source = `export function serialize(items: { id: string }[], settings: object) {
    const lines: string[] = [];
    let item: { id: string };
    for (item of items) {
      const perItem = { id: item.id, fixed: settings, item };
      const invariant = { settings };
      lines.push(JSON.stringify(item));
      lines.push(JSON.stringify(perItem));
      lines.push(JSON.stringify(invariant));
      lines.push(JSON.stringify(perItem.fixed));
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [9, 10],
  );
});

test('json-stringify-in-loop follows only the selected field of a fresh object alias', () => {
  const source = `export function serialize(items: { id: string }[], settings: string) {
    const lines: string[] = [];
    for (const item of items) {
      const selected = { id: item.id, fixed: settings };
      lines.push(JSON.stringify(selected.id));
      const sibling = { id: item.id, fixed: settings };
      lines.push(JSON.stringify(sibling['fixed']));
      const mutated = { id: item.id };
      mutated.id = settings;
      lines.push(JSON.stringify(mutated.id));
      const reordered = { id: item.id };
      lines.push((reordered.id = settings, JSON.stringify(reordered.id)));
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 10, 12],
  );
});

test('json-stringify-in-loop treats a const saved only for output as per-item output', () => {
  const source = `export function serialize(items: string[], settings: object, log: (text: string) => void) {
    const lines: string[] = [];
    for (const item of items) {
      const line = JSON.stringify(item);
      lines.push(line + '\\n');
      const shared = JSON.stringify(settings);
      lines.push(shared);
      const reused = JSON.stringify(item);
      lines.push(reused);
      log(reused);
      const logged = JSON.stringify(item);
      log(logged);
      let mutable = JSON.stringify(item);
      lines.push(mutable);
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6, 8, 11, 13],
  );
});

test('json-stringify-in-loop counts the uses of each saved string apart from shadowing names', () => {
  const source = `export function serialize(items: string[], log: (text: string) => void) {
    const lines: string[] = [];
    for (const item of items) {
      const first = JSON.stringify(item);
      const second = JSON.stringify(item);
      const third = JSON.stringify(item);
      lines.push(first);
      lines.push(second);
      log(second);
      lines.push(third);
      {
        const first = item;
        const third = JSON.stringify(item);
        log(first);
        log(third);
      }
    }
    return lines;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 13],
  );
});

test('json-stringify-in-loop ignores a for-of iterable but reports its body and repeated iterables', () => {
  const source = `export function serialize(groups: string[], settings: object, consume: (value: unknown) => void) {
    for (const part of JSON.stringify(settings).split(',')) consume(part);
    for (const part of JSON['stringify'](settings)) consume(part);
    for (const group of groups) {
      for (const part of JSON.stringify(settings)) consume(part + group);
    }
    for (const group of groups) consume(JSON['stringify'](settings) + group);
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 7],
  );
});

test('json-stringify-in-loop stays quiet outside loops and in test files', () => {
  const outsideLoop = `export function serializeOnce(items: unknown[]) {
    return JSON.stringify(items);
  }`;
  assert.equal(findingsFor(outsideLoop, 'json-stringify-in-loop').length, 0);

  const inTestFile = `export function logAll(items: unknown[]) {
    return items.map((item) => JSON.stringify(item));
  }`;
  assert.equal(findingsFor(inTestFile, 'json-stringify-in-loop', {}, 'sample.test.ts').length, 0);

  const wrappedReturn = `export function serializeWrapped(items: { body: unknown }[]) {
    return items.map((item) => {
      return (<string>JSON.stringify(item.body))!;
    });
  }`;
  assert.equal(findingsFor(wrappedReturn, 'json-stringify-in-loop').length, 0);

  const equalityAndThrow = `export function diffAttrs(pairs: { a: unknown; b: unknown; id: string }[]) {
    for (const pair of pairs) {
      if (JSON.stringify(pair.a) === JSON.stringify(pair.b)) continue;
      if (!pair.a) throw new Error(JSON.stringify(pair.id));
    }
  }`;
  assert.equal(findingsFor(equalityAndThrow, 'json-stringify-in-loop').length, 0);
});

test('json-stringify-in-loop reports serialization in throws caught within the loop', () => {
  const source = `export function inspect(items: unknown[]) {
    for (const item of items) {
      try {
        throw new Error(JSON.stringify(item));
      } catch (error) {
        console.error(error);
      }
    }
  }`;
  assert.equal(findingsFor(source, 'json-stringify-in-loop').length, 1);
});

test('json-stringify-in-loop ignores serialization on a path that throws out of a while loop', () => {
  const source = `export function inspect(read: () => { failed: boolean }) {
    while (true) {
      const result = read();
      if (result.failed) throw new Error(JSON.stringify(result));
    }
  }`;
  assert.equal(findingsFor(source, 'json-stringify-in-loop').length, 0);
});

test('json-stringify-in-loop ignores a throw out of a synchronous array callback but not an async one', () => {
  const synchronous = `export function connect(relations: { position: unknown }[], insert: (value: unknown) => void) {
    relations.forEach((relation) => {
      try {
        insert(relation);
      } catch {
        throw new Error('Bad position ' + JSON.stringify(relation.position));
      }
    });
  }`;
  assert.equal(findingsFor(synchronous, 'json-stringify-in-loop').length, 0);
  const asynchronous = `export async function connectAll(relations: { position: unknown }[]) {
    await Promise.all(
      relations.map(async (relation) => {
        if (!relation.position) throw new Error(JSON.stringify(relation));
      }),
    );
  }`;
  assert.equal(findingsFor(asynchronous, 'json-stringify-in-loop').length, 1);
});

test('json-stringify-in-loop follows aliases indexed by the iteration for equality', () => {
  const source = `export function compare(left: unknown[], right: { child(index: number): unknown }) {
    for (let index = 0; index < left.length; index++) {
      const oldValue = left[index];
      const newValue = right.child(index);
      if (JSON.stringify(oldValue) !== JSON.stringify(newValue)) return false;
    }
    return true;
  }`;
  assert.equal(findingsFor(source, 'json-stringify-in-loop').length, 0);
});

test('json-stringify-in-loop skips logger diagnostics before an escaping throw while keeping unthrown or non-logger calls', () => {
  const clean = `
    declare const Logger: { warn(msg: string, meta: object): void };
    export function verify(items: Array<{ user?: { id: string } }>, authId: string) {
      for (const item of items) {
        if (!item.user || item.user.id === authId) continue;
        Logger.warn('mismatch', { claimedUserId: JSON.stringify(item.user.id), authId });
        throw new Error('AuthorizationFailed');
      }
    }
  `;
  assert.equal(findingsFor(clean, 'json-stringify-in-loop').length, 0);

  const controls = `
    declare const Logger: { warn(msg: string, meta: object): void };
    declare function parse(raw: string): void;
    export function verify(items: Array<{ user?: { id: string } }>, authId: string) {
      for (const item of items) {
        if (item.user && item.user.id !== authId) {
          Logger.warn('mismatch', { claimedUserId: JSON.stringify(item.user.id) });
        }
        if (item.user?.id === 'bad') {
          parse(JSON.stringify(item.user.id));
          throw new Error('Bad');
        }
      }
    }
  `;
  assert.deepEqual(
    findingsFor(controls, 'json-stringify-in-loop').map(({ line }) => line),
    [7, 10],
  );
});

test('json-stringify-in-loop ignores loop-local serialized fields stored into per-item output records', () => {
  const clean = `
    type ResponseEntry = { content?: { example?: unknown } };
    export function parseResponses(responses: Record<string, ResponseEntry>) {
      const res: Record<string, { name: string; body: string }> = {};
      for (const [key, value] of Object.entries(responses)) {
        const mediaObject = value.content;
        let stringifiedBody = '';
        if (mediaObject && mediaObject.example !== undefined) {
          stringifiedBody = typeof mediaObject.example === 'string'
            ? mediaObject.example
            : JSON.stringify(mediaObject.example, null, 2);
        }
        res[key] = { name: key, body: stringifiedBody };
      }
      return res;
    }
  `;
  assert.equal(findingsFor(clean, 'json-stringify-in-loop').length, 0);

  const controls = `
    type ResponseEntry = { content?: { example?: unknown } };
    declare function syncHelper(body: string): void;
    export function parseBad(responses: Record<string, ResponseEntry>, sharedDefaults: object) {
      const res: Record<string, { name: string; body: string }> = {};
      for (const [key, value] of Object.entries(responses)) {
        const mediaObject = value.content;
        let invariantBody = '';
        if (mediaObject) {
          invariantBody = JSON.stringify(sharedDefaults, null, 2);
        }
        let reusedBody = '';
        if (mediaObject?.example !== undefined) {
          reusedBody = JSON.stringify(mediaObject.example, null, 2);
          syncHelper(reusedBody);
        }
        res[key] = { name: key, body: invariantBody + reusedBody };
      }
      return res;
    }
  `;
  assert.deepEqual(
    findingsFor(controls, 'json-stringify-in-loop').map(({ line }) => line),
    [10, 14],
  );
});

test('node-event-listener-leak distinguishes a fresh DOM element from a reused loop receiver', () => {
  const source = `export function render(items: string[], onClick: () => void) {
    const shared = document.createElement('button');
    for (const item of items) {
      const button = document.createElement('button');
      button.addEventListener('click', () => console.log(item));
      shared.addEventListener('click', () => onClick());
    }
  }`;
  const findings = findingsFor(source, 'node-event-listener-leak');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6],
  );
});

test('node-event-listener-leak requires the same socket property to be freshly allocated on every path', () => {
  const source = `const net = require('net');
function openSocket(handle) { return net.Socket({ handle }); }
function cachedSocket() { return socketPool.shared; }
function connect(this: { pid: number; pending: number }, streams, ready, onClose) {
  for (const stream of streams) {
    if (stream.handle) {
      stream.socket = openSocket(stream.handle);
      if (ready && this.pid !== 0) {
        this.pending++;
        stream.socket.on('close', onClose);
      }
    }
    stream.socket = cachedSocket();
    stream.socket.on('close', onClose);
    if (ready) stream.socket = openSocket(stream.handle);
    stream.socket.on('close', onClose);
    stream.socket = openSocket(stream.handle);
    for (const name of stream.events) {
      stream.socket.on(name, onClose);
    }
    stream.socket = openSocket(stream.handle);
    stream.socket = socketPool.shared;
    stream.socket.on('close', onClose);
    stream.other = openSocket(stream.handle);
    stream.socket.on('close', onClose);
  }
}
function customDriver(streams, net) {
  for (const stream of streams) {
    stream.socket = net.Socket();
    stream.socket.on('close', handleClose);
  }
}
function replacedFactory() { return net.Socket(); }
replacedFactory = cachedSocket;
function reusedFactory(streams, handleClose) {
  for (const stream of streams) {
    stream.socket = replacedFactory();
    stream.socket.on('close', handleClose);
  }
}
class SharedStream {
  get socket() { return socketPool.shared; }
  set socket(value) {}
}
function accessors(streams: SharedStream[], handleClose) {
  for (const stream of streams) {
    stream.socket = net.Socket();
    stream.socket.on('close', handleClose);
  }
}
function builtInAlias(streams, handleClose) {
  const { Socket } = require('node:net');
  for (const stream of streams) {
    stream.socket = new Socket();
    stream.socket.on('close', handleClose);
  }
}`;
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    [14, 16, 19, 23, 25, 31, 39, 49],
  );
});

test('node-event-listener-leak preserves warnings across counter updates with observable coercion', () => {
  const source = `import { Socket } from 'node:net';
const shared = new Socket();
class Watcher {
  pending = { valueOf: () => { this.stream.socket = shared; return 0; } };
  stream = { socket: shared };
  attach(names: string[], listener: () => void) {
    const stream = this.stream;
    for (const name of names) {
      stream.socket = new Socket();
      this.pending++;
      stream.socket.on(name, listener);
    }
  }
}
function unknown(this: { pending: any }, streams, listener) {
  for (const stream of streams) {
    stream.socket = new Socket();
    this.pending++;
    stream.socket.on('close', listener);
  }
}
function numericUnion(this: { pending: 0 | 1 | 2n }, streams, listener) {
  for (const stream of streams) {
    stream.socket = new Socket();
    this.pending++;
    stream.socket.on('close', listener);
  }
}
function mixed(this: { pending: number | { valueOf(): number } }, streams, listener) {
  for (const stream of streams) {
    stream.socket = new Socket();
    this.pending++;
    stream.socket.on('close', listener);
  }
}`;
  const warnings = lint(source).filter((finding) => finding.ruleId === 'node-event-listener-leak');
  assert.deepEqual(
    warnings.map(({ line }) => line),
    [11, 19, 33],
  );
});

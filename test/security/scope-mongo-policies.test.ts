import { test } from 'node:test';
import { assertScopeFindings, scope } from './scope-policy-helpers.js';

test('Mongoose models must pin the configured path unless query middleware proves it', () => {
  const files = {
    'node_modules/mongoose/index.d.ts': `
      export declare class Schema<T = unknown> {
        constructor(definition: object);
        pre(hook: string | string[], fn: (this: Query<unknown>) => void): this;
        pre(hook: string, options: object, fn: (this: Query<unknown>) => void): this;
        index(keys: object): this;
        add(paths: object): this;
        plugin(callback: () => void): this;
      }
      export interface Query<R> extends AsyncIterable<R> {
        where(filter: object): Query<R>;
        where(path: string, value?: unknown): Query<R>;
        equals(value: unknown): Query<R>;
        in(values: unknown[]): Query<R>;
        ne(value: unknown): Query<R>;
        mod(values: number[]): Query<R>;
        then(callback: (rows: R) => void): Promise<void>;
        exec(): Promise<R>;
        catch(callback: (error: unknown) => void): Promise<R>;
        finally(callback: () => void): Promise<R>;
        cursor(): QueryCursor<R>;
        clone(): Query<R>;
        getFilter(): Record<string, unknown>;
        merge(filter: object): Query<R>;
        populate(path: string): Query<R>;
        lean(): Query<R>;
        limit(count: number): Query<R>;
        setOptions(options: object): Query<R>;
        session(session: object): Query<R>;
        maxTimeMS(limit: number): Query<R>;
        setQuery(filter: object): Query<R>;
      }
      export interface Aggregate {
        lookup(options: object): Aggregate;
        sort(specification: object): Aggregate;
        pipeline(): object[];
        exec(): Promise<object[]>;
      }
      export interface QueryCursor<R> { next(): Promise<R | null>; on(event: string, cb: () => void): this; }
      export interface Model<T> {
        find(filter?: object, projection?: object, options?: object): Query<T[]>;
        findOne(filter?: object, projection?: object): Query<T | null>;
        findById(id: unknown): Query<T | null>;
        updateOne(filter: object, update: object): Query<unknown>;
        deleteOne(filter: object): Query<unknown>;
        replaceOne(filter: object, replacement: object): Query<unknown>;
        create(...docs: object[]): Promise<T>;
        aggregate(pipeline: object[]): Aggregate;
      }
      export declare class Connection {
        plugin(handler: () => void): void;
        model<T>(name: string, schema: Schema<T>): Model<T>;
      }
      export declare const models: Record<string, Model<unknown> | undefined>;
      export declare function plugin(handler: () => void): void;
      export declare function model<T>(name: string, schema?: Schema<T>): Model<T>;
    `,
  };
  const source = `import { model, models, Query, Schema } from 'mongoose';
import { requireOrg } from '@app/auth';
declare const options: object;
const InvoiceSchema = new Schema({});
const Invoice = model('Invoice', InvoiceSchema);
const AccountSchema = new Schema({});
AccountSchema.pre('find', () => undefined);
const Account = model('Account', AccountSchema);
const ScopedSchema = new Schema({});
ScopedSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const Scoped = model('Scoped', ScopedSchema);
const ArraySchema = new Schema({});
ArraySchema.pre(['find', 'findOne'], function () { this.where({ organizationId: requireOrg() }); });
const ArrayModel = model('ArrayModel', ArraySchema);
const IndexedSchema = new Schema({});
IndexedSchema.index({ organizationId: 1 });
IndexedSchema.add({ title: { type: String } });
IndexedSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
function namedScope(this: Query<unknown>) { this.where({ organizationId: requireOrg() }); }
IndexedSchema.pre('findOne', { query: true }, namedScope);
const Indexed = model('Indexed', IndexedSchema);
const CachedSchema = new Schema({});
CachedSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const Cached = models.Cached ?? model('Cached', CachedSchema);
const LateSchema = new Schema({});
const Late = model('Late', LateSchema);
LateSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const AuditSchema = new Schema({});
AuditSchema.pre('save', () => undefined);
const Audit = model('Audit', AuditSchema);
const ConditionalSchema = new Schema({});
if (Math.random() > 0.5) {
  ConditionalSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
}
const Conditional = model('Conditional', ConditionalSchema);
declare const OptionalSchema: Schema | undefined;
OptionalSchema?.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const Optional = model('Optional', OptionalSchema);
const PluginSchema = new Schema({});
PluginSchema.plugin(() => undefined);
PluginSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const Plugin = model('Plugin', PluginSchema);
declare function configure(schema: Schema): void;
const ExternalSchema = new Schema({});
configure(ExternalSchema);
ExternalSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const External = model('External', ExternalSchema);
const ReconfiguredSchema = new Schema({});
ReconfiguredSchema.pre('find', function () { this.where({ organizationId: 'other' }); });
ReconfiguredSchema.pre('findOne', function () { if (Math.random() > 0.5) this.setQuery({}); });
function editFilter(this: Query<unknown>) { const query = this; query.setQuery({}); }
ReconfiguredSchema.pre('updateOne', editFilter);
const Reconfigured = model('Reconfigured', ReconfiguredSchema);
Reconfigured.find({ organizationId: requireOrg() }); // contextual
Reconfigured.findOne({ organizationId: requireOrg() }); // contextual
Reconfigured.updateOne({ organizationId: requireOrg() }, { total: 1 }); // contextual
const DocumentOnlySchema = new Schema({});
DocumentOnlySchema.pre('updateOne', { query: false, document: true }, function () { this.setQuery({}); });
const DocumentOnly = model('DocumentOnly', DocumentOnlySchema);
DocumentOnly.updateOne({ organizationId: requireOrg() }, { total: 1 });
Invoice.find({ organizationId: requireOrg() }).lean();
const HelpersSchema = new Schema({});
function setFilter(query: Query<unknown>) { query.setQuery({}); }
HelpersSchema.pre('find', function () { setFilter(this); });
HelpersSchema.pre('findOne', function () { this.getFilter().organizationId = 'other'; });
const Helpers = model('Helpers', HelpersSchema);
Helpers.find({ organizationId: requireOrg() }); // contextual
Helpers.findOne({ organizationId: requireOrg() }); // contextual
const FilterEditsSchema = new Schema({});
declare const inputFilter: Record<string, unknown>;
const reset = (query: Query<unknown>) => query.setQuery({});
FilterEditsSchema.pre('find', function () { const filter = this.getFilter(); delete filter.organizationId; });
FilterEditsSchema.pre('findOne', function () { Object.assign(this.getFilter(), inputFilter); });
FilterEditsSchema.pre('updateOne', function () { this.merge(inputFilter); });
FilterEditsSchema.pre('deleteOne', function () { reset(this); });
const FilterEdits = model('FilterEdits', FilterEditsSchema);
FilterEdits.find({ organizationId: requireOrg() }); // contextual
FilterEdits.findOne({ organizationId: requireOrg() }); // contextual
FilterEdits.updateOne({ organizationId: requireOrg() }, { total: 1 }); // contextual
FilterEdits.deleteOne({ organizationId: requireOrg() }); // contextual
const NestedFilterEditsSchema = new Schema({});
NestedFilterEditsSchema.pre('find', function () { (() => this.setQuery({}))(); });
NestedFilterEditsSchema.pre('findOne', function () {
  const filter = this.getFilter();
  Object.assign(filter, { label: 'invoice' });
  const dormant = () => this.setQuery({});
});
const NestedFilterEdits = model('NestedFilterEdits', NestedFilterEditsSchema);
NestedFilterEdits.find({ organizationId: requireOrg() }); // contextual
NestedFilterEdits.findOne({ organizationId: requireOrg() });
const FluentEditsSchema = new Schema({});
FluentEditsSchema.pre('find', function () { this.where('organizationId').equals('other'); });
FluentEditsSchema.pre('findOne', function () { this.where('organizationId').setQuery({}); });
FluentEditsSchema.pre('updateOne', function () { this.where('label').equals('draft'); });
FluentEditsSchema.pre('deleteOne', function () { this.where('organizationId'); });
FluentEditsSchema.pre('replaceOne', function () { this.where('organizationId').in(['other']); });
const FluentEdits = model('FluentEdits', FluentEditsSchema);
FluentEdits.find({ organizationId: requireOrg() }); // contextual
FluentEdits.findOne({ organizationId: requireOrg() }); // contextual
FluentEdits.updateOne({ organizationId: requireOrg() }, { total: 1 });
FluentEdits.deleteOne({ organizationId: requireOrg() });
FluentEdits.replaceOne({ organizationId: requireOrg() }, { organizationId: requireOrg() }); // contextual
const FieldEditsSchema = new Schema({});
FieldEditsSchema.pre('find', function () {
  const filter = this.getFilter() as { organizationId: number };
  filter.organizationId += 1;
});
FieldEditsSchema.pre('findOne', function () {
  const filter = this.getFilter() as { organizationId: number };
  filter.organizationId++;
});
FieldEditsSchema.pre('updateOne', function () {
  const filter = this.getFilter() as { label: number };
  filter.label++;
});
FieldEditsSchema.pre('deleteOne', function () {
  let filter: Record<string, unknown>;
  filter = this.getFilter();
  filter.organizationId = 'other';
});
const FieldEdits = model('FieldEdits', FieldEditsSchema);
FieldEdits.find({ organizationId: requireOrg() }); // contextual
FieldEdits.findOne({ organizationId: requireOrg() }); // contextual
FieldEdits.updateOne({ organizationId: requireOrg() }, { total: 1 });
FieldEdits.deleteOne({ organizationId: requireOrg() }); // contextual
const AliasEditsSchema = new Schema({});
function adjustScope(filter: Record<string, unknown>) { filter.organizationId = 'other'; }
function replaceLocalFilter(filter: Record<string, unknown>) { filter = {}; filter.organizationId = 'draft'; }
AliasEditsSchema.pre('find', function () { adjustScope(this.getFilter()); });
AliasEditsSchema.pre('deleteOne', function () { replaceLocalFilter(this.getFilter()); });
AliasEditsSchema.pre('findOne', function () {
  let filter = this.getFilter();
  filter = {};
  filter.organizationId = 'draft';
});
const AliasEdits = model('AliasEdits', AliasEditsSchema);
AliasEdits.find({ organizationId: requireOrg() }); // contextual
AliasEdits.findOne({ organizationId: requireOrg() });
AliasEdits.deleteOne({ organizationId: requireOrg() });
const OpaqueEditsSchema = new Schema({});
declare function configureQuery(query: Query<unknown>): void;
declare function inspectFilter(filter: Record<string, unknown>): void;
OpaqueEditsSchema.pre('find', function () { configureQuery(this); });
OpaqueEditsSchema.pre('findOne', function () { inspectFilter(this.getFilter()); });
OpaqueEditsSchema.pre('deleteOne', function () { console.log(this.getFilter()); });
const OpaqueEdits = model('OpaqueEdits', OpaqueEditsSchema);
OpaqueEdits.find({ organizationId: requireOrg() }); // contextual
OpaqueEdits.findOne({ organizationId: requireOrg() }); // contextual
OpaqueEdits.deleteOne({ organizationId: requireOrg() });
interface ReportQuery extends Query<unknown[]> { applicable(): Query<unknown[]>; }
(Invoice.find({ organizationId: requireOrg() }) as ReportQuery).applicable(); // contextual
Invoice.find({ organizationId: requireOrg() }).setQuery({}); // report
(Invoice.find({ organizationId: requireOrg() })).setQuery({}); // report
Invoice.find({ organizationId: requireOrg() }).setQuery({ organizationId: requireOrg() });
Invoice.find({ organizationId: requireOrg() }).where({ organizationId: 'other' }); // report
Invoice.find({ organizationId: requireOrg() }).where({ total: 1 });
Invoice.find({ organizationId: requireOrg() }).where('organizationId', requireOrg()).equals('other'); // report
Invoice.find({ organizationId: requireOrg() }).where('organizationId', requireOrg()).in(['other']); // report
Invoice.find({ organizationId: { $eq: requireOrg() } }).where('organizationId').in(['other']); // contextual
Invoice.find({ organizationId: requireOrg() }).where('organizationId').in(['other']); // report
Invoice.find({ organizationId: requireOrg() }).where('organizationId', requireOrg()).mod([2, 0]); // contextual
Invoice.find({ organizationId: requireOrg() })['setQuery']({}); // report
function buildScopedQuery() { return Invoice.find({ organizationId: requireOrg() }); } // contextual
declare function handleQuery(query: object): void;
handleQuery(Invoice.find({ organizationId: requireOrg() })); // contextual
handleQuery({ query: Invoice.find({ organizationId: requireOrg() }) }); // contextual
const propertyHolder = { query: Invoice.find({ organizationId: requireOrg() }) }; // contextual
propertyHolder.query = Invoice.find({ organizationId: requireOrg() }); // contextual
const list = [Invoice.find({ organizationId: requireOrg() })]; // contextual
const sibling = Invoice.find({ organizationId: requireOrg() }), siblingResult = handleQuery(sibling); // contextual
Invoice.find({ organizationId: requireOrg() }).where('total', 1).equals(2);
Invoice.find({ $or: [{ organizationId: requireOrg() }] }).where({ $or: [{ total: 1 }] }); // contextual
Invoice.find({ organizationId: requireOrg() }).where({ $or: [{ total: 1 }] });
async function storedQuery() {
  const unsafe = Invoice.find({ organizationId: requireOrg() }); // report
  unsafe.setQuery({});
  await unsafe;
  let escaped = Invoice.find({ organizationId: requireOrg() }); // contextual
  if (Math.random() > 0.5) escaped.setQuery({});
  await escaped;
  const safe = Invoice.find({ organizationId: requireOrg() });
  safe.where({ total: 1 });
  await safe;
  const safeAssigned = Invoice.find({ organizationId: requireOrg() });
  const rows = await safeAssigned;
  let assigned: ReturnType<typeof Invoice.find>;
  assigned = Invoice.find({ organizationId: requireOrg() }); // report
  assigned.setQuery({});
  await assigned;
  const restored = Invoice.find({ organizationId: requireOrg() });
  restored.setQuery({});
  restored.setQuery({ organizationId: requireOrg() });
  return restored;
}

async function repeatScopedRead() {
  const original = Invoice.find({ organizationId: requireOrg() });
  await original;
  const replaced = original.clone();
  replaced.setQuery({}); // report
  await replaced;
  const restored = original.clone();
  restored.setQuery({});
  restored.setQuery({ organizationId: requireOrg() });
  await restored;
  const unused = original.clone();
  unused.setQuery({});
  const rechecked = original.clone();
  rechecked.setQuery({});
  rechecked.where({ organizationId: requireOrg() });
  await rechecked;
  const linked = (original!).clone();
  linked.setQuery({}); // report
  await linked;
  const checkedAgain = original.clone();
  checkedAgain.setQuery({});
  checkedAgain.where('organizationId').equals(requireOrg());
  await checkedAgain;
  const narrowed = original.clone();
  narrowed.where('organizationId').equals('other'); // report
  await narrowed;
  const unverified = original.clone();
  unverified.setQuery({ organizationId: requireOrg() });
  unverified.merge(inputFilter); // contextual
  await unverified;
  const returning = original.clone();
  returning.setQuery({}); // report
  const handedOff = original.clone();
  handedOff.setQuery({}); // contextual
  handleQuery(handedOff);
  handleQuery(original.clone().setQuery({})); // contextual
  handleQuery(original.clone().setQuery({ organizationId: requireOrg() }));
  original.clone().setQuery({}).catch(() => undefined); // report
  original.clone().setQuery({}).finally(() => undefined); // report
  await original.clone().setQuery({}).cursor().next(); // report
  await original.clone().cursor().next();
  const opaque = original.clone(); // contextual
  if (Math.random() > 0.5) opaque.setQuery({});
  await opaque;
  return returning;
}
declare module 'mongoose' {
  interface Query<R> { configureFilter(): Query<R>; }
}
async function directClonePlugin() {
  const source = Invoice.find({ organizationId: requireOrg() });
  await source;
  await source.clone().configureFilter(); // contextual
}
async function streamClone() {
  const source = Invoice.find({ organizationId: requireOrg() });
  await source.exec().then(() => undefined).catch(() => undefined).finally(() => undefined);
  source.clone().setQuery({}).exec().then(() => undefined).finally(() => undefined); // report
  for await (const item of source.clone().setQuery({})) { // report
    void item;
  }
  const scoped = source.clone();
  scoped.setQuery({ organizationId: requireOrg() }); // contextual
  if (Math.random() > 0.5) scoped.setQuery({});
  await scoped;
}
async function runFirstClone() {
  const source = Invoice.find({ organizationId: requireOrg() }); // contextual
  await source.clone();
  const secondClone = source.clone();
  secondClone.setQuery({}); // report
  await secondClone;
}
async function cloneFollowUps() {
  let mutable = Invoice.find({ organizationId: requireOrg() });
  await mutable;
  await mutable.clone().setQuery({}); // report
  const earlyClone = mutable.clone();
  await mutable.exec();
  earlyClone.setQuery({}); // report
  await earlyClone;
  const sib = Invoice.find({ organizationId: requireOrg() }), sibRes = await sib.exec(); // contextual
  void sibRes;
  await sib.clone().setQuery({}); // report
  await mutable.then(() => mutable.clone().setQuery({})); // report
  const firstGen = mutable.clone();
  await firstGen;
  await firstGen.clone().setQuery({}); // report
  await mutable.clone().setQuery({}).where('organizationId').ne(requireOrg()); // report
  mutable.clone().setQuery({}).cursor().on('data', () => undefined); // report
  handleQuery(mutable.clone()); // contextual
}
Invoice.find({}).setQuery({ organizationId: requireOrg() }).where({ organizationId: 'other' }); // report
Invoice.find({ _id: '1' }); // report
Invoice.find().where({ organizationId: requireOrg() }); // contextual
Invoice.find({ $or: [{ organizationId: requireOrg() }, { public: true }] }); // report
Invoice.find({ organizationId: { $eq: requireOrg() } });
Invoice.findById('1'); // report
Invoice.updateOne({ organizationId: requireOrg() }, { total: 1 });
Invoice.updateOne({ organizationId: requireOrg() }, { total: 1 }).setQuery({}); // report
Invoice.updateOne({ organizationId: requireOrg() }, { organizationId: 'other' }).setQuery({ organizationId: requireOrg() }); // report
Invoice.updateOne({ organizationId: requireOrg() }, { $set: { organizationId: 'other' } }); // report
Invoice.updateOne({ organizationId: requireOrg() }, { organizationId: 'other' }); // report
Invoice.create({ organizationId: requireOrg() });
Invoice.create({ organizationId: requireOrg() }, { total: 1 }); // report
Invoice.create({ organizationId: requireOrg() }, { organizationId: requireOrg() });
Invoice.create([{ organizationId: requireOrg() }], { session: options });
Invoice.create({ organizationId: requireOrg() }, { session: options }); // report
Invoice.create({ total: 1 }); // report
Invoice.find({ organizationId: requireOrg() }).populate('lines'); // contextual
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]);
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).lookup({ from: 'lines' }); // contextual
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }, { $lookup: { from: 'lines' } }]); // contextual
Invoice.aggregate([{ $group: { _id: null } }]); // report
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).sort({ total: 1 });
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline().length;
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline().slice();
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline().reverse(); // contextual
Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline().length = 0; // contextual
const inspectPipeline = Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline();
inspectPipeline.length;
const storedPipeline = Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).pipeline(); // contextual
storedPipeline.reverse();
declare function acceptAggregate(value: object): void;
acceptAggregate(Invoice.aggregate([{ $match: { organizationId: requireOrg() } }])); // contextual
const savedAggregate = Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]); // contextual
acceptAggregate(savedAggregate);
acceptAggregate(Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]).exec());
async function runSavedAggregate() {
  const saved = Invoice.aggregate([{ $match: { organizationId: requireOrg() } }]);
  const stages = saved.pipeline();
  stages.length;
  saved.pipeline().slice();
  await saved.exec();
}
Account.find({}); // report
Account.create({ total: 1 }); // report
Scoped.find({});
Scoped.find().then(() => undefined);
Scoped.find().exec().then(() => undefined);
const readArguments = [{}, {}, options] as const;
Scoped.find(...readArguments); // report
model('Scoped').find({}); // report
model('Scoped').find({ organizationId: requireOrg() });
Scoped.find().lean().limit(10);
Scoped.find().session(options);
Scoped.find().maxTimeMS(1000);
(Scoped.find()).setOptions(options); // report
const stored = Scoped.find({}); // report
stored.setOptions(options);
Cached.find({}); // report
function createScopedQuery() {
  const LocalSchema = new Schema({});
  LocalSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
  const Local = model('Local', LocalSchema);
  Local.find({});
}
Scoped.find({}, { organizationId: 1 });
Scoped.find().populate('lines'); // contextual
Scoped.find({}, undefined, options); // report
Scoped.find().setOptions(options); // report
ArrayModel.find({});
ArrayModel.findOne({});
Indexed.find({});
Indexed.findOne({});
const AliasedSchema = new Schema({});
AliasedSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const schemaAlias = AliasedSchema;
configure(schemaAlias);
const AliasOwner = model('AliasOwner', AliasedSchema);
AliasOwner.find({}); // report
const MutableSchema = new Schema({});
MutableSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
let Mutable = model('Mutable', MutableSchema);
Mutable = model('Mutable', new Schema({}));
Mutable.find({}); // report
Scoped.create({ total: 1 }); // report
Late.find({}); // report
Audit.find({}); // report
Conditional.find({}); // report
Optional.find({}); // report
Plugin.find({}); // report
External.find({}); // report
`;
  assertScopeFindings('mongoose-scope-unverified', source, files, {
    mongooseScopes: {
      Invoice: scope,
      Reconfigured: scope,
      FluentEdits: scope,
      FieldEdits: scope,
      AliasEdits: scope,
      OpaqueEdits: scope,
      Helpers: scope,
      FilterEdits: scope,
      NestedFilterEdits: scope,
      DocumentOnly: scope,
      Account: scope,
      Scoped: scope,
      ArrayModel: scope,
      Indexed: scope,
      AliasOwner: scope,
      Mutable: scope,
      Cached: scope,
      Local: scope,
      Late: scope,
      Audit: scope,
      Conditional: scope,
      Optional: scope,
      Plugin: scope,
      External: scope,
    },
  });
  const opaqueSchemaAdd = source
    .replaceAll(' // report', '')
    .replaceAll(' // contextual', '')
    .replace('IndexedSchema.add({ title: { type: String } });', 'IndexedSchema.add(options);')
    .replace('Indexed.find({});', 'Indexed.find({}); // report')
    .replace('Indexed.findOne({});', 'Indexed.findOne({}); // report');
  assertScopeFindings('mongoose-scope-unverified', opaqueSchemaAdd, files, { mongooseScopes: { Indexed: scope } });
  const globalPlugin = `import { model, plugin, Schema } from 'mongoose';
import { requireOrg } from '@app/auth';
let installPlugin = plugin;
installPlugin(() => undefined);
const GlobalSchema = new Schema({});
GlobalSchema.pre('find', function () { this.where({ organizationId: requireOrg() }); });
const Global = model('Global', GlobalSchema);
Global.find({}); // report
`;
  assertScopeFindings('mongoose-scope-unverified', globalPlugin, files, { mongooseScopes: { Global: scope } });
  const appliedPlugin = globalPlugin
    .replace('installPlugin(() => undefined);', 'plugin.call(undefined, () => undefined);')
    .replace('let installPlugin = plugin;', '');
  assertScopeFindings('mongoose-scope-unverified', appliedPlugin, files, { mongooseScopes: { Global: scope } });
  const assignedPlugin = globalPlugin.replace(
    'let installPlugin = plugin;',
    'let first; first = plugin; let installPlugin = first;',
  );
  assertScopeFindings('mongoose-scope-unverified', assignedPlugin, files, { mongooseScopes: { Global: scope } });
  const mutableReceiver = globalPlugin
    .replace('{ model, plugin, Schema }', '{ model, Connection, Schema }')
    .replace('const Global = model(', 'const Global = connection.model(')
    .replace(
      'let installPlugin = plugin;',
      'declare const connection: Connection; let receiver: any; receiver = connection;',
    )
    .replace('installPlugin(() => undefined);', 'receiver.plugin(() => undefined);');
  assertScopeFindings('mongoose-scope-unverified', mutableReceiver, files, { mongooseScopes: { Global: scope } });
  const pluginArgument = globalPlugin
    .replace('let installPlugin = plugin;', 'function installPlugin(register: any) { register(() => undefined); }')
    .replace('installPlugin(() => undefined);', 'installPlugin(plugin);');
  assertScopeFindings('mongoose-scope-unverified', pluginArgument, files, { mongooseScopes: { Global: scope } });
  const requiredPlugin = globalPlugin.replace(
    'let installPlugin = plugin;',
    "const { plugin: installPlugin } = require('mongoose');",
  );
  assertScopeFindings('mongoose-scope-unverified', requiredPlugin, files, { mongooseScopes: { Global: scope } });
  const wrappedPlugin = globalPlugin
    .replace('{ model, plugin, Schema }', '{ model, Connection, Schema }')
    .replace('const Global = model(', 'const Global = connection.model(')
    .replace(
      'let installPlugin = plugin;',
      'declare const connection: Connection; function installPlugin(owner: any) { owner.plugin(() => undefined); }',
    )
    .replace('installPlugin(() => undefined);', 'installPlugin(connection);');
  assertScopeFindings('mongoose-scope-unverified', wrappedPlugin, files, { mongooseScopes: { Global: scope } });
  const arrowPlugin = wrappedPlugin.replace(
    'function installPlugin(owner: any) { owner.plugin(() => undefined); }',
    'const installPlugin = (owner: any) => owner.plugin(() => undefined);',
  );
  assertScopeFindings('mongoose-scope-unverified', arrowPlugin, files, { mongooseScopes: { Global: scope } });
  const unusedPlugin = globalPlugin.replace('installPlugin(() => undefined);', '').replace(' // report', '');
  assertScopeFindings('mongoose-scope-unverified', unusedPlugin, files, { mongooseScopes: { Global: scope } });
  const boundPlugin = globalPlugin.replace(
    'let installPlugin = plugin;',
    'let installPlugin = plugin.bind(undefined);',
  );
  assertScopeFindings('mongoose-scope-unverified', boundPlugin, files, { mongooseScopes: { Global: scope } });
  const unusedBoundPlugin = boundPlugin.replace('installPlugin(() => undefined);', '').replace(' // report', '');
  assertScopeFindings('mongoose-scope-unverified', unusedBoundPlugin, files, { mongooseScopes: { Global: scope } });
  const connectionPlugin = globalPlugin
    .replace('{ model, plugin, Schema }', '{ model, Connection, Schema }')
    .replace('const Global = model(', 'const Global = connection.model(')
    .replace(
      'let installPlugin = plugin;',
      'declare const connection: Connection; const { plugin: installPlugin } = connection;',
    );
  assertScopeFindings('mongoose-scope-unverified', connectionPlugin, files, { mongooseScopes: { Global: scope } });
});

test('MongoDB collections named by literal must pin the configured field', () => {
  const files = {
    'node_modules/mongodb/index.d.ts': `
      export declare class Collection<T> {
        find(filter?: object): unknown;
        updateOne(filter: object, update: object): Promise<unknown>;
        deleteMany(filter?: object): Promise<unknown>;
        insertOne(doc: object): Promise<unknown>;
        estimatedDocumentCount(): Promise<number>;
      }
      export declare class Db {
        collection<T = object>(name: string): Collection<T>;
      }
    `,
  };
  const source = `import { Db } from 'mongodb';
import { requireOrg } from '@app/auth';
declare const db: Db;
const invoices = db.collection('invoices');
invoices.find({ organizationId: requireOrg() });
invoices.find({}); // report
db.collection('invoices').deleteMany({ _id: 'x' }); // report
invoices.updateOne({ organizationId: requireOrg() }, { $set: { total: 1 } });
invoices.updateOne({ organizationId: requireOrg() }, { $setOnInsert: { organizationId: requireOrg() } });
invoices.updateOne({ organizationId: requireOrg() }, { $setOnInsert: { organizationId: 'other' } }); // report
invoices.updateOne({ organizationId: requireOrg() }, { total: 1 }); // report
invoices.insertOne({ organizationId: requireOrg(), total: 1 });
invoices.insertOne({ total: 1 }); // report
invoices.estimatedDocumentCount(); // report
db.collection('notes').find({});
`;
  assertScopeFindings('mongodb-scope-unverified', source, files, { mongodbScopes: { invoices: scope } });
});

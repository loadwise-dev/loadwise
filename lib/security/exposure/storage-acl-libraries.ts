// storage-object-public-acl beyond upload options: S3 ACL, bucket policy and Block Public Access
// commands, Google Cloud Storage makePublic, ACL and IAM grants, Azure Blob container access and
// MinIO bucket policies and ACL metadata. Every call needs import or type evidence of its library.
import { globExpression } from '../../shared/system/glob.js';
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { declaredTypeImport, importedFrom, stripExpression } from '../bindings.js';
import { initializerOf } from '../injection/shared.js';
import { effectiveDataProperty, isFalse, isFullyLiteral, nameText, objectLiteralOf, unwrap } from './literals.js';
import { publicAssetsPattern, publicAssetsReason, publicS3Acls, readWriteAcls } from './storage-acl.js';
import type { CallExpression, Expression, Identifier, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const ruleId = 'storage-object-public-acl';
const publicMessage =
  'This makes the bucket or its objects readable by everyone. Keep storage private and hand out short-lived signed URLs (for example with getSignedUrl).';
const accessBlockMessage =
  'This turns off S3 Block Public Access, so public ACLs and bucket policies take effect. Keep it on and hand out short-lived presigned URLs.';
const maxDepth = 4;

const s3Modules = new Set(['@aws-sdk/client-s3', 'aws-sdk', 'aws-sdk/clients/s3']);
const gcsModules = new Set(['@google-cloud/storage']);
const azureModules = new Set(['@azure/storage-blob']);
const minioModules = new Set(['minio']);

// Commands (v3) and client methods (v2) whose options carry a canned `ACL`.
const s3AclCalls = new Set([
  'PutObjectAclCommand',
  'PutBucketAclCommand',
  'CreateBucketCommand',
  'putObjectAcl',
  'putBucketAcl',
  'createBucket',
]);
const s3PolicyCalls = new Set(['PutBucketPolicyCommand', 'putBucketPolicy']);
const s3AccessBlockCalls = new Set(['PutPublicAccessBlockCommand', 'putPublicAccessBlock']);
const s3AccessBlockDeletes = new Set(['DeletePublicAccessBlockCommand', 'deletePublicAccessBlock']);
const policyAccessBlockFlags = ['BlockPublicPolicy', 'RestrictPublicBuckets'];
const gcsEveryone = new Set(['allUsers', 'allAuthenticatedUsers']);
const gcsEveryoneAdders = new Set(['addAllUsers', 'addAllAuthenticatedUsers']);
const gcsReadOnlyRoles = new Set([
  'roles/storage.objectViewer',
  'roles/storage.legacyObjectReader',
  'roles/storage.legacyBucketReader',
]);
const azurePublicAccess = new Set(['blob', 'container']);
const minioUploads = new Set(['putObject', 'fPutObject']);
// Methods each library check reads, so other calls skip the library lookup.
const gcsMethods = new Set(['makePublic', 'add', 'setPolicy', ...gcsEveryoneAdders]);
const azureMethods = new Set(['create', 'createIfNotExists', 'createContainer', 'setAccessPolicy']);
const minioMethods = new Set(['setBucketPolicy', ...minioUploads]);
// Calls that only read the options or policy object passed to them.
const valueReaders = new Set([
  'stringify',
  ...s3AclCalls,
  ...s3PolicyCalls,
  ...s3AccessBlockCalls,
  ...gcsMethods,
  ...azureMethods,
  ...minioMethods,
]);
const locationProperties = new Set(['Bucket', 'Key', 'bucket', 'key', 'destination']);

type Access = 'read' | 'write';
type Call = CallExpression | NewExpression;

// The called name: `PutObjectAclCommand` in `new PutObjectAclCommand(...)`, `makePublic` in
// `file.makePublic()`.
function calledName(call: Call) {
  const callee = unwrap(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

function receiverOf(call: Call): Expression | undefined {
  const callee = unwrap(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
}

// True when `expression` is an import from one of `modules`, a value annotated with one of its
// types, or a value created from one through `const` aliases and member calls: `bucket` after
// `const bucket = new Storage().bucket('b')`.
function fromLibrary(
  expression: Expression | undefined,
  modules: ReadonlySet<string>,
  context: SecurityRuleContext,
  depth = 0,
): boolean {
  const value = stripExpression(expression);
  if (!value || depth > maxDepth) return false;
  if (ts.isCallExpression(value) || ts.isNewExpression(value)) {
    const module = context.libraryCall(value)?.module;
    return (module !== undefined && modules.has(module)) || fromLibrary(receiverOf(value), modules, context, depth + 1);
  }
  const binding =
    ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)
      ? declaredTypeImport(value, context.checker)
      : undefined;
  if (binding && modules.has(binding.module)) return true;
  if (ts.isPropertyAccessExpression(value)) return fromLibrary(value.expression, modules, context, depth + 1);
  if (!ts.isIdentifier(value)) return false;
  const imported = importedFrom(value, context.checker);
  if (imported) return modules.has(imported.module);
  return fromLibrary(initializerOf(value, context.checker), modules, context, depth + 1);
}

function callFromLibrary(call: Call, modules: ReadonlySet<string>, context: SecurityRuleContext) {
  const module = context.libraryCall(call)?.module;
  return (module !== undefined && modules.has(module)) || fromLibrary(receiverOf(call), modules, context);
}

// Text naming where the data lives: the receiver (and the `const` it was created from), string
// arguments and Bucket/Key options.
function locationText(call: Call, context: SecurityRuleContext) {
  const parts: string[] = [];
  const receiver = stripExpression(receiverOf(call));
  if (receiver) {
    parts.push(receiver.getText());
    // `bucket.iam.setPolicy()`: the bucket name sits in the initializer of the chain's root.
    let root: Expression = receiver;
    while (ts.isPropertyAccessExpression(root) || ts.isCallExpression(root)) root = stripExpression(root.expression);
    const created = ts.isIdentifier(root) ? initializerOf(root, context.checker) : undefined;
    if (created) parts.push(created.getText());
  }
  for (const argument of call.arguments ?? []) {
    const value = unwrap(argument);
    if (ts.isStringLiteralLike(value)) parts.push(value.text);
    const options = objectLiteralOf(argument, context.checker);
    for (const property of options?.properties ?? []) {
      const name = property.name && nameText(property.name);
      if (ts.isPropertyAssignment(property) && name !== undefined && locationProperties.has(name))
        parts.push(property.initializer.getText());
    }
  }
  return parts.join(' ');
}

function report(node: Node, call: Call, access: Access, context: SecurityRuleContext, message = publicMessage) {
  const looksPublic = access === 'read' && publicAssetsPattern.test(locationText(call, context));
  context.report(node, ruleId, message, looksPublic ? publicAssetsReason : undefined);
}

// Only a string literal: a member such as `settings.PublicRead` can hold any value.
function literalText(expression: Expression | undefined) {
  const value = unwrap(expression);
  return value && ts.isStringLiteralLike(value) ? value.text : undefined;
}

// The property the SDK reads for `name`; undefined when a later spread or computed key may override
// it.
function optionProperty(literal: ObjectLiteralExpression, name: string) {
  const property = effectiveProperty(literal, name);
  if (property === 'unknown' || !property) return;
  if (ts.isPropertyAssignment(property)) return { property, value: unwrap(property.initializer) };
  if (ts.isShorthandPropertyAssignment(property)) return { property, value: property.name };
}

function constDeclaration(identifier: Identifier, context: SecurityRuleContext) {
  const symbol = ts.isShorthandPropertyAssignment(identifier.parent)
    ? context.checker.getShorthandAssignmentValueSymbol(identifier.parent)
    : context.checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  return hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ? declaration : undefined;
}

// True when a reference only hands the whole value on: inside literals that end up as an argument
// of a reading call, or as the initializer of another unchanged `const`.
function readsWhole(reference: Node, context: SecurityRuleContext, depth: number): boolean {
  let node = reference;
  for (;;) {
    const parent = node.parent;
    const wraps =
      ts.isParenthesizedExpression(parent) ||
      ts.isAsExpression(parent) ||
      ts.isNonNullExpression(parent) ||
      ts.isArrayLiteralExpression(parent) ||
      ts.isObjectLiteralExpression(parent) ||
      ts.isShorthandPropertyAssignment(parent) ||
      ts.isSpreadElement(parent) ||
      ts.isSpreadAssignment(parent) ||
      (ts.isPropertyAssignment(parent) && parent.initializer === node);
    if (!wraps) break;
    node = parent;
  }
  const parent = node.parent;
  if (ts.isCallExpression(parent) || ts.isNewExpression(parent)) {
    const name = calledName(parent);
    return (
      (parent.arguments ?? []).some((argument) => argument === node) && name !== undefined && valueReaders.has(name)
    );
  }
  return (
    ts.isVariableDeclaration(parent) &&
    parent.initializer === node &&
    ts.isIdentifier(parent.name) &&
    constantInitializer(parent.name, context, depth + 1) !== undefined
  );
}

// The initializer of a `const` in this file that nothing can have changed: every other reference
// only reads it whole. A field write, method call or other escape could make the initializer stale.
function constantInitializer(identifier: Identifier, context: SecurityRuleContext, depth = 0): Expression | undefined {
  const declaration = depth > maxDepth ? undefined : constDeclaration(identifier, context);
  if (!declaration?.initializer || declaration.getSourceFile() !== context.sourceFile) return;
  const name = declaration.name;
  let changed = false;
  const visit = (node: Node) => {
    if (changed) return;
    if (
      ts.isIdentifier(node) &&
      node !== name &&
      node.text === name.getText() &&
      constDeclaration(node, context) === declaration &&
      !readsWhole(node, context, depth)
    )
      changed = true;
    else ts.forEachChild(node, visit);
  };
  visit(context.sourceFile);
  return changed ? undefined : unwrap(declaration.initializer);
}

// An options object literal, written in place or held by an unchanged `const`.
function optionsLiteral(expression: Expression | undefined, context: SecurityRuleContext) {
  let value = unwrap(expression);
  if (value && ts.isIdentifier(value)) value = constantInitializer(value, context);
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function firstOptions(call: Call, context: SecurityRuleContext) {
  return optionsLiteral(call.arguments?.[0], context);
}

// A literal value as plain data; `undefined` marks anything not stated literally, including
// objects with spreads or computed keys.
type StaticValue = string | boolean | StaticValue[] | { [key: string]: StaticValue } | undefined;

function objectValue(literal: ObjectLiteralExpression, context: SecurityRuleContext, depth: number): StaticValue {
  if (!isFullyLiteral(literal)) return;
  const result: { [key: string]: StaticValue } = {};
  for (const property of literal.properties) {
    const name = property.name && nameText(property.name);
    if (name === undefined) return;
    if (ts.isPropertyAssignment(property)) result[name] = staticValue(property.initializer, context, depth + 1);
    else if (ts.isShorthandPropertyAssignment(property)) result[name] = staticValue(property.name, context, depth + 1);
    else return;
  }
  return result;
}

function staticValue(expression: Expression | undefined, context: SecurityRuleContext, depth = 0): StaticValue {
  const value = unwrap(expression);
  if (!value || depth > maxDepth * 2) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (isFalse(value)) return false;
  if (ts.isIdentifier(value)) return staticValue(constantInitializer(value, context), context, depth + 1);
  if (ts.isArrayLiteralExpression(value))
    return value.elements.map((element) =>
      ts.isSpreadElement(element) ? undefined : staticValue(element, context, depth + 1),
    );
  if (ts.isObjectLiteralExpression(value)) return objectValue(value, context, depth);
}

function isRecord(value: StaticValue): value is { [key: string]: StaticValue } {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function listOf(value: StaticValue): StaticValue[] {
  return Array.isArray(value) ? value : [value];
}

// The policy document a `Policy` value states: a JSON string, or `JSON.stringify` of a literal.
function policyDocument(expression: Expression | undefined, context: SecurityRuleContext): StaticValue {
  let value = unwrap(expression);
  if (value && ts.isIdentifier(value)) value = constantInitializer(value, context);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) {
    try {
      const parsed: StaticValue = JSON.parse(value.text);
      return parsed;
    } catch {
      return;
    }
  }
  const callee = ts.isCallExpression(value) ? unwrap(value.expression) : undefined;
  if (callee?.getText() === 'JSON.stringify' && ts.isCallExpression(value))
    return staticValue(value.arguments[0], context);
}

const publicWriteActions = [
  's3:putobject',
  's3:deleteobject',
  's3:putobjectacl',
  's3:createbucket',
  's3:replicateobject',
  's3:bypassgovernanceretention',
];

function actionAccess(action: StaticValue): Access | undefined {
  if (typeof action !== 'string') return;
  const name = action.toLowerCase();
  if (/^s3:(?:put|delete|abort|restore|create|replicate|bypass)/.test(name)) return 'write';
  if (/[?*]/.test(name) && publicWriteActions.some((candidate) => matchesAction(name, candidate))) return 'write';
  return /^s3:(?:get|list)/.test(name) ? 'read' : undefined;
}

function grantsEveryone(principal: StaticValue) {
  if (principal === '*') return true;
  return isRecord(principal) && listOf(principal.AWS).includes('*');
}

function matchesAction(pattern: StaticValue, action: string) {
  if (typeof pattern !== 'string') return true;
  return globExpression(pattern.toLowerCase()).test(action.toLowerCase());
}

// An unconditional Deny that can reach anonymous callers overrides a matching Allow. Unknown
// principals and actions count as matching, so the rule stays quiet when it cannot tell.
function deniesEveryone(statement: { [key: string]: StaticValue }, action: string, resource: StaticValue) {
  if (statement.Effect !== 'Deny' || 'Condition' in statement) return false;
  if (
    'NotResource' in statement ||
    ('Resource' in statement &&
      !listOf(statement.Resource).includes('*') &&
      !listOf(resource).every((item) => listOf(statement.Resource).includes(item)))
  )
    return false;
  const reachesEveryone =
    'NotPrincipal' in statement || statement.Principal === undefined || grantsEveryone(statement.Principal);
  // NotAction denies every action except the literal patterns it lists.
  const coversAction =
    'NotAction' in statement
      ? !listOf(statement.NotAction).some((pattern) => typeof pattern === 'string' && matchesAction(pattern, action))
      : listOf(statement.Action).some((pattern) => matchesAction(pattern, action));
  return reachesEveryone && coversAction;
}

// The widest access an unconditional `Allow` to Principal `*` grants that no Deny takes back; a
// Condition can restrict an Allow, so such statements stay quiet.
function publicPolicyAccess(policy: StaticValue): Access | undefined {
  if (!isRecord(policy)) return;
  const statements = listOf(policy.Statement);
  if (!statements.every((statement) => isRecord(statement) && typeof statement.Effect === 'string')) return;
  const records = statements.filter(isRecord);
  let widest: Access | undefined;
  for (const statement of records) {
    if (statement.Effect !== 'Allow' || 'Condition' in statement) continue;
    if (!grantsEveryone(statement.Principal)) continue;
    for (const action of listOf(statement.Action)) {
      if (typeof action !== 'string' || records.some((other) => deniesEveryone(other, action, statement.Resource)))
        continue;
      const access = actionAccess(action);
      if (access === 'write') return access;
      widest = access ?? widest;
    }
  }
  return widest;
}

function checkS3(call: Call, name: string, context: SecurityRuleContext) {
  const options = firstOptions(call, context);
  if (s3AccessBlockDeletes.has(name)) return report(call, call, 'read', context, accessBlockMessage);
  if (!options) return;
  if (s3AclCalls.has(name)) {
    const acl = optionProperty(options, 'ACL');
    const value = literalText(acl?.value);
    if (!acl || value === undefined || !publicS3Acls.has(value)) return;
    return report(acl.property, call, readWriteAcls.has(value) ? 'write' : 'read', context);
  }
  if (s3PolicyCalls.has(name)) {
    const policy = optionProperty(options, 'Policy');
    const access = policy && publicPolicyAccess(policyDocument(policy.value, context));
    if (policy && access) report(policy.property, call, access, context);
    return;
  }
  const configuration = optionsLiteral(optionProperty(options, 'PublicAccessBlockConfiguration')?.value, context);
  if (!configuration || !isFullyLiteral(configuration)) return;
  // AWS reads an omitted flag as false. With both policy flags off a public bucket policy takes
  // effect whatever the ACL flags say.
  const isOff = (flag: string) => {
    const setting = effectiveDataProperty(configuration, flag);
    return setting === undefined || (setting !== null && isFalse(setting.value));
  };
  if (policyAccessBlockFlags.every(isOff)) report(configuration, call, 'read', context, accessBlockMessage);
}

function gcsRoleAccess(role: string | undefined): Access {
  return role !== undefined && /WRITER|OWNER/i.test(role) ? 'write' : 'read';
}

function checkGcs(call: CallExpression, name: string, context: SecurityRuleContext) {
  const receiver = stripExpression(receiverOf(call));
  const receiverName = receiver && ts.isPropertyAccessExpression(receiver) ? receiver.name.text : undefined;
  if (name === 'makePublic') return report(call, call, 'read', context);
  if (
    gcsEveryoneAdders.has(name) &&
    receiverName !== undefined &&
    ['readers', 'writers', 'owners'].includes(receiverName)
  )
    return report(call, call, receiverName === 'readers' ? 'read' : 'write', context);
  const options = firstOptions(call, context);
  if (!options) return;
  if (name === 'add' && receiverName === 'acl') {
    const entity = optionProperty(options, 'entity');
    const value = literalText(entity?.value);
    if (entity && value !== undefined && gcsEveryone.has(value))
      report(entity.property, call, gcsRoleAccess(literalText(optionProperty(options, 'role')?.value)), context);
    return;
  }
  if (name !== 'setPolicy' || receiverName !== 'iam') return;
  const policy = staticValue(options, context);
  const bindings = isRecord(policy) ? listOf(policy.bindings).filter(isRecord) : [];
  const publicBindings = bindings.filter((binding) =>
    listOf(binding.members).some((member) => typeof member === 'string' && gcsEveryone.has(member)),
  );
  if (!publicBindings.length) return;
  const readOnly = publicBindings.every(
    (binding) => typeof binding.role === 'string' && gcsReadOnlyRoles.has(binding.role),
  );
  report(call, call, readOnly ? 'read' : 'write', context);
}

// `blob` lets anyone read blobs by URL; `container` also lets anyone list them.
function checkAzure(call: CallExpression, name: string, context: SecurityRuleContext) {
  if (name === 'setAccessPolicy') {
    const access = literalText(call.arguments[0]);
    if (access !== undefined && azurePublicAccess.has(access)) report(call.arguments[0], call, 'read', context);
    return;
  }
  const optionsIndex = name === 'createContainer' ? 1 : 0;
  const options = optionsLiteral(call.arguments[optionsIndex], context);
  const access = options && optionProperty(options, 'access');
  const value = literalText(access?.value);
  if (access && value !== undefined && azurePublicAccess.has(value)) report(access.property, call, 'read', context);
}

function checkMinio(call: CallExpression, name: string, context: SecurityRuleContext) {
  if (name === 'setBucketPolicy') {
    const access = publicPolicyAccess(policyDocument(call.arguments[1], context));
    if (access) report(call.arguments[1], call, access, context);
    return;
  }
  if (!minioUploads.has(name)) return;
  for (const argument of call.arguments) {
    const metadata = optionsLiteral(argument, context);
    const key = metadata?.properties
      .map((property) => property.name && nameText(property.name))
      .find((name) => name?.toLowerCase() === 'x-amz-acl');
    const acl = metadata && key !== undefined ? optionProperty(metadata, key) : undefined;
    const value = literalText(acl?.value);
    if (acl && value !== undefined && publicS3Acls.has(value))
      return report(acl.property, call, readWriteAcls.has(value) ? 'write' : 'read', context);
  }
}

function isS3Call(name: string) {
  return (
    s3AclCalls.has(name) || s3PolicyCalls.has(name) || s3AccessBlockCalls.has(name) || s3AccessBlockDeletes.has(name)
  );
}

function check(call: Call, context: SecurityRuleContext) {
  const name = calledName(call);
  if (name === undefined) return;
  if (isS3Call(name)) {
    if (callFromLibrary(call, s3Modules, context)) checkS3(call, name, context);
    return;
  }
  if (!ts.isCallExpression(call)) return;
  if (gcsMethods.has(name) && callFromLibrary(call, gcsModules, context)) return checkGcs(call, name, context);
  if (azureMethods.has(name) && callFromLibrary(call, azureModules, context)) return checkAzure(call, name, context);
  if (minioMethods.has(name) && callFromLibrary(call, minioModules, context)) checkMinio(call, name, context);
}

export { check };

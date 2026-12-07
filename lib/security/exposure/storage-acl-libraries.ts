// storage-object-public-acl beyond upload options: S3 ACL, bucket policy and Block Public Access
// commands, Google Cloud Storage makePublic, ACL and IAM grants, Azure Blob container access and
// MinIO bucket policies and ACL metadata. Every call needs import or type evidence of its library.
import { ts } from '../../performance/engine/compiler.js';
import { declaredTypeImport, importedFrom, stripExpression } from '../bindings.js';
import { initializerOf } from '../injection/shared.js';
import { findProperty, isFalse, isFullyLiteral, nameText, objectLiteralOf, unwrap } from './literals.js';
import { publicAssetsPattern, publicAssetsReason, publicS3Acls, readWriteAcls } from './storage-acl.js';
import type { CallExpression, Expression, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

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
const accessBlockFlags = ['BlockPublicAcls', 'IgnorePublicAcls', 'BlockPublicPolicy', 'RestrictPublicBuckets'];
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
    const root = ts.isIdentifier(receiver) ? initializerOf(receiver, context.checker) : undefined;
    if (root) parts.push(root.getText());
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

function literalText(expression: Expression | undefined) {
  const value = unwrap(expression);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  return ts.isPropertyAccessExpression(value) ? value.name.text : undefined;
}

function firstOptions(call: Call, context: SecurityRuleContext) {
  return objectLiteralOf(call.arguments?.[0], context.checker);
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
  if (ts.isIdentifier(value)) return staticValue(initializerOf(value, context.checker), context, depth + 1);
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
  if (value && ts.isIdentifier(value)) value = unwrap(initializerOf(value, context.checker));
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

function actionAccess(action: StaticValue): Access | undefined {
  if (typeof action !== 'string') return;
  const name = action.toLowerCase();
  if (name === '*' || name === 's3:*' || /^s3:(?:put|delete|abort|restore)/.test(name)) return 'write';
  return /^s3:(?:get|list)/.test(name) ? 'read' : undefined;
}

function grantsEveryone(principal: StaticValue) {
  if (principal === '*') return true;
  return isRecord(principal) && listOf(principal.AWS).includes('*');
}

// The widest access an unconditional `Allow` to Principal `*` grants; a Condition can restrict it,
// so such statements stay quiet.
function publicPolicyAccess(policy: StaticValue): Access | undefined {
  if (!isRecord(policy)) return;
  let widest: Access | undefined;
  for (const statement of listOf(policy.Statement)) {
    if (!isRecord(statement) || statement.Effect !== 'Allow' || 'Condition' in statement) continue;
    if (!grantsEveryone(statement.Principal)) continue;
    for (const action of listOf(statement.Action)) {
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
    const acl = findProperty(options, 'ACL');
    const value = literalText(acl?.value);
    if (!acl || value === undefined || !publicS3Acls.has(value)) return;
    return report(acl.property, call, readWriteAcls.has(value) ? 'write' : 'read', context);
  }
  if (s3PolicyCalls.has(name)) {
    const policy = findProperty(options, 'Policy');
    const access = policy && publicPolicyAccess(policyDocument(policy.value, context));
    if (policy && access) report(policy.property, call, access, context);
    return;
  }
  const configuration = objectLiteralOf(
    findProperty(options, 'PublicAccessBlockConfiguration')?.value,
    context.checker,
  );
  if (!configuration || !isFullyLiteral(configuration)) return;
  if (accessBlockFlags.every((flag) => isFalse(findProperty(configuration, flag)?.value)))
    report(configuration, call, 'read', context, accessBlockMessage);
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
    const entity = findProperty(options, 'entity');
    const value = literalText(entity?.value);
    if (entity && value !== undefined && gcsEveryone.has(value))
      report(entity.property, call, gcsRoleAccess(literalText(findProperty(options, 'role')?.value)), context);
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
    if (access !== undefined && azurePublicAccess.has(access))
      report(call.arguments[0], call, access === 'blob' ? 'read' : 'write', context);
    return;
  }
  const optionsIndex = name === 'createContainer' ? 1 : 0;
  const options = objectLiteralOf(call.arguments[optionsIndex], context.checker);
  const access = options && findProperty(options, 'access');
  const value = literalText(access?.value);
  if (access && value !== undefined && azurePublicAccess.has(value))
    report(access.property, call, value === 'blob' ? 'read' : 'write', context);
}

function checkMinio(call: CallExpression, name: string, context: SecurityRuleContext) {
  if (name === 'setBucketPolicy') {
    const access = publicPolicyAccess(policyDocument(call.arguments[1], context));
    if (access) report(call.arguments[1], call, access, context);
    return;
  }
  if (!minioUploads.has(name)) return;
  for (const argument of call.arguments) {
    const metadata = objectLiteralOf(argument, context.checker);
    const acl = metadata?.properties.find(
      (property) => property.name && nameText(property.name)?.toLowerCase() === 'x-amz-acl',
    );
    const value = acl && ts.isPropertyAssignment(acl) ? literalText(acl.initializer) : undefined;
    if (acl && value !== undefined && publicS3Acls.has(value))
      return report(acl, call, readWriteAcls.has(value) ? 'write' : 'read', context);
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

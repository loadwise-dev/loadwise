import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';

const ruleId = 'storage-object-public-acl';
const stubs = {
  'node_modules/@aws-sdk/client-s3/index.d.ts': [
    'export declare class S3Client { send(command: object): Promise<unknown>; }',
    'export declare class PutObjectAclCommand { constructor(input: object); }',
    'export declare class PutBucketAclCommand { constructor(input: object); }',
    'export declare class CreateBucketCommand { constructor(input: object); }',
    'export declare class PutBucketPolicyCommand { constructor(input: object); }',
    'export declare class PutPublicAccessBlockCommand { constructor(input: object); }',
    'export declare class DeletePublicAccessBlockCommand { constructor(input: object); }',
  ].join('\n'),
  'node_modules/@google-cloud/storage/index.d.ts': [
    'export declare class Acl { add(options: object): Promise<unknown>; readers: { addAllUsers(): Promise<unknown> }; }',
    'export declare class Iam { setPolicy(policy: object): Promise<unknown>; }',
    'export declare class File { acl: Acl; makePublic(): Promise<unknown>; }',
    'export declare class Bucket { acl: Acl; iam: Iam; file(name: string): File; makePublic(): Promise<unknown>; }',
    'export declare class Storage { bucket(name: string): Bucket; }',
  ].join('\n'),
  'node_modules/@azure/storage-blob/index.d.ts': [
    'export declare class ContainerClient {',
    '  create(options?: object): Promise<unknown>;',
    '  createIfNotExists(options?: object): Promise<unknown>;',
    '  setAccessPolicy(access?: string, acl?: object[]): Promise<unknown>;',
    '}',
    'export declare class BlobServiceClient {',
    '  static fromConnectionString(value: string): BlobServiceClient;',
    '  getContainerClient(name: string): ContainerClient;',
    '  createContainer(name: string, options?: object): Promise<unknown>;',
    '}',
  ].join('\n'),
  'node_modules/minio/index.d.ts': [
    'export declare class Client {',
    '  constructor(options: object);',
    '  setBucketPolicy(bucket: string, policy: string): Promise<void>;',
    '  putObject(bucket: string, name: string, data: unknown, size?: number, meta?: object): Promise<unknown>;',
    '}',
  ].join('\n'),
};

const s3Header = [
  "import { S3Client, PutObjectAclCommand, PutBucketAclCommand, CreateBucketCommand, PutBucketPolicyCommand, PutPublicAccessBlockCommand, DeletePublicAccessBlockCommand } from '@aws-sdk/client-s3';",
  'const s3 = new S3Client();',
].join('\n');
const gcsHeader = [
  "import { Storage, File } from '@google-cloud/storage';",
  'const storage = new Storage();',
  "const bucket = storage.bucket('reports');",
].join('\n');
const azureHeader = [
  "import { BlobServiceClient } from '@azure/storage-blob';",
  "const service = BlobServiceClient.fromConnectionString('');",
  "const container = service.getContainerClient('invoices');",
].join('\n');
const minioHeader = ["import * as Minio from 'minio';", 'const minio = new Minio.Client({});'].join('\n');
const publicReadPolicy = JSON.stringify({
  Version: '2012-10-17',
  Statement: [{ Effect: 'Allow', Principal: '*', Action: ['s3:GetObject'], Resource: ['arn:aws:s3:::b/*'] }],
});

function defaultCount(source: string) {
  return defaultFindingsOf(ruleId, source, stubs).length;
}

function count(source: string) {
  return findingsOf(ruleId, source, stubs).length;
}

test('S3 ACL, bucket policy and Block Public Access commands are reported', () => {
  const source = [
    s3Header,
    "s3.send(new PutObjectAclCommand({ Bucket: 'b', Key: 'k', ACL: 'public-read' }));",
    "s3.send(new PutBucketAclCommand({ Bucket: 'b', ACL: 'public-read' }));",
    "s3.send(new CreateBucketCommand({ Bucket: 'b', ACL: 'public-read-write' }));",
    "const policy = { Version: '2012-10-17', Statement: [{ Effect: 'Allow', Principal: { AWS: '*' }, Action: 's3:GetObject', Resource: 'arn:aws:s3:::b/*' }] };",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify(policy) }));",
    `s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: '${publicReadPolicy}' }));`,
    "s3.send(new PutPublicAccessBlockCommand({ Bucket: 'b', PublicAccessBlockConfiguration: { BlockPublicAcls: false, IgnorePublicAcls: false, BlockPublicPolicy: false, RestrictPublicBuckets: false } }));",
    "s3.send(new DeletePublicAccessBlockCommand({ Bucket: 'b' }));",
  ].join('\n');
  assert.equal(defaultCount(source), 7);
});

test('Block Public Access with both policy flags omitted or false is reported, all flags on is quiet', () => {
  const accessBlock = (configuration: string) =>
    `${s3Header}\ns3.send(new PutPublicAccessBlockCommand({ Bucket: 'b', PublicAccessBlockConfiguration: ${configuration} }));`;
  for (const configuration of [
    '{ BlockPublicAcls: true, IgnorePublicAcls: true }',
    '{ BlockPublicAcls: true, IgnorePublicAcls: true, BlockPublicPolicy: false }',
    '{}',
  ])
    assert.equal(defaultCount(accessBlock(configuration)), 1, configuration);
  const allOn =
    '{ BlockPublicAcls: true, IgnorePublicAcls: true, BlockPublicPolicy: true, RestrictPublicBuckets: true }';
  assert.equal(count(accessBlock(allOn)), 0);
  assert.equal(count(accessBlock('{ get BlockPublicPolicy() { return true; }, RestrictPublicBuckets: false }')), 0);
  assert.equal(count(accessBlock('{ RestrictPublicBuckets: true }')), 0);
});

test('private, conditional and unknown S3 settings are quiet', () => {
  const source = [
    s3Header,
    'declare const ACL: any;',
    'declare const statements: any[];',
    "s3.send(new PutObjectAclCommand({ Bucket: 'b', Key: 'k', ACL: 'private' }));",
    "s3.send(new PutBucketAclCommand({ Bucket: 'b', ACL }));",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject', Condition: { StringEquals: { 'aws:SourceVpce': 'vpce-1' } } }] }) }));",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: [{ Effect: 'Allow', Principal: { AWS: 'arn:aws:iam::1:root' }, Action: 's3:GetObject' }] }) }));",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: statements }) }));",
    "s3.send(new PutPublicAccessBlockCommand({ Bucket: 'b', PublicAccessBlockConfiguration: { BlockPublicAcls: false, IgnorePublicAcls: false, BlockPublicPolicy: true, RestrictPublicBuckets: false } }));",
  ].join('\n');
  assert.equal(count(source), 0);
});

test('S3 command names without the SDK import are quiet', () => {
  const source = [
    'declare const PutBucketAclCommand: any;',
    "new PutBucketAclCommand({ Bucket: 'b', ACL: 'public-read' });",
  ].join('\n');
  assert.equal(count(source), 0);
});

test('Google Cloud Storage makePublic, ACL and IAM grants are reported', () => {
  const source = [
    gcsHeader,
    "bucket.file('a.pdf').makePublic();",
    'bucket.makePublic();',
    "bucket.file('a.pdf').acl.add({ entity: 'allUsers', role: 'READER' });",
    'bucket.acl.readers.addAllUsers();',
    "bucket.iam.setPolicy({ bindings: [{ role: 'roles/storage.objectViewer', members: ['allUsers'] }] });",
    'function share(file: File) { return file.makePublic(); }',
  ].join('\n');
  assert.equal(defaultCount(source), 6);
});

test('Google Cloud Storage grants to named users and look-alike makePublic are quiet', () => {
  const source = [
    gcsHeader,
    'declare const doc: { makePublic(): void };',
    'doc.makePublic();',
    "bucket.file('a.pdf').acl.add({ entity: 'user-a@example.com', role: 'READER' });",
    "bucket.iam.setPolicy({ bindings: [{ role: 'roles/storage.objectViewer', members: ['user:a@example.com'] }] });",
  ].join('\n');
  assert.equal(count(source), 0);
});

test('Azure container public access is reported; blob access on asset containers is contextual', () => {
  const source = [
    azureHeader,
    "container.create({ access: 'container' });",
    "container.createIfNotExists({ access: 'blob' });",
    "service.createContainer('invoices', { access: 'blob' });",
    "container.setAccessPolicy('blob');",
    "service.getContainerClient('assets').create({ access: 'blob' });",
  ].join('\n');
  const findings = findingsOf(ruleId, source, stubs);
  assert.equal(findings.length, 5);
  assert.equal(findings.filter((finding) => finding.contextualReason).length, 1);
});

test('Azure private containers and other create calls are quiet', () => {
  const source = [
    azureHeader,
    'container.create();',
    'container.createIfNotExists({});',
    'container.setAccessPolicy();',
    'declare const repo: { create(options: object): void };',
    "repo.create({ access: 'blob' });",
  ].join('\n');
  assert.equal(count(source), 0);
});

test('MinIO public bucket policies and x-amz-acl metadata are reported', () => {
  const source = [
    minioHeader,
    `minio.setBucketPolicy('b', '${publicReadPolicy}');`,
    "minio.putObject('b', 'k', 'data', 4, { 'x-amz-acl': 'public-read' });",
  ].join('\n');
  assert.equal(defaultCount(source), 2);
});

test('MinIO private policies and metadata are quiet', () => {
  const source = [
    minioHeader,
    "minio.setBucketPolicy('b', JSON.stringify({ Statement: [{ Effect: 'Deny', Principal: '*', Action: 's3:GetObject' }] }));",
    "minio.putObject('b', 'k', 'data', 4, { 'x-amz-acl': 'private', 'Content-Type': 'text/plain' });",
    'declare const other: { setBucketPolicy(bucket: string, policy: string): void };',
    `other.setBucketPolicy('b', '${publicReadPolicy}');`,
  ].join('\n');
  assert.equal(count(source), 0);
});

test('member ACLs, later overrides, mutated policies and matching Denys are quiet', () => {
  const source = [
    s3Header,
    gcsHeader,
    azureHeader,
    minioHeader,
    'declare const overrides: object;',
    "const settings = { PublicRead: 'private' } as const;",
    "s3.send(new PutBucketAclCommand({ Bucket: 'b', ACL: settings.PublicRead }));",
    "s3.send(new PutBucketAclCommand({ Bucket: 'b', ACL: 'public-read', ...overrides }));",
    "container.create({ access: 'container', ...overrides });",
    "minio.putObject('b', 'k', 'data', 4, { 'x-amz-acl': 'public-read', ...overrides });",
    "const binding = { role: 'roles/storage.objectViewer', members: ['allUsers'] };",
    'const policy = { bindings: [binding] };',
    "binding.members = ['user:a@example.com'];",
    'bucket.iam.setPolicy(policy);',
    "const statements = [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }, { Effect: 'Deny', Principal: '*', Action: 's3:*' }];",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: statements }) }));",
  ].join('\n');
  assert.equal(count(source), 0);
});

test('unchanged policies, earlier spreads and conditional Denys still report', () => {
  const source = [
    s3Header,
    gcsHeader,
    'declare const defaults: object;',
    "const binding = { role: 'roles/storage.objectViewer', members: ['allUsers'] };",
    'bucket.iam.setPolicy({ bindings: [binding] });',
    "s3.send(new PutBucketAclCommand({ ...defaults, Bucket: 'b', ACL: 'public-read' }));",
    "const transportOnly = { Effect: 'Deny', Principal: '*', Action: 's3:*', Condition: { Bool: { 'aws:SecureTransport': 'false' } } };",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }, transportOnly] }) }));",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }, { Effect: 'Deny', Principal: '*', Action: 's3:PutObject' }] }) }));",
  ].join('\n');
  assert.equal(defaultCount(source), 4);
});

test('public object wildcards are not cancelled by a Deny for a different resource', () => {
  const source = [
    s3Header,
    "const statements = [{ Effect: 'Allow', Principal: '*', Action: 's3:*Object', Resource: 'bucket/*' }, { Effect: 'Deny', Principal: '*', Action: 's3:*', Resource: 'other/*' }];",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: statements }) }));",
  ].join('\n');
  assert.equal(defaultCount(source), 1);
});

test('a Deny whose NotAction excludes the allowed read does not hide it', () => {
  const source = [
    s3Header,
    "const statements = [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }, { Effect: 'Deny', Principal: '*', NotAction: 's3:GetObject' }];",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: statements }) }));",
    "const denyAllButList = [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }, { Effect: 'Deny', Principal: '*', NotAction: 's3:ListBucket' }];",
    "s3.send(new PutBucketPolicyCommand({ Bucket: 'b', Policy: JSON.stringify({ Statement: denyAllButList }) }));",
  ].join('\n');
  assert.equal(defaultCount(source), 1);
});

test('read-only grants on asset buckets and containers are contextual through member chains', () => {
  const source = [
    "import { Storage } from '@google-cloud/storage';",
    "import { BlobServiceClient } from '@azure/storage-blob';",
    "const assets = new Storage().bucket('assets');",
    "assets.iam.setPolicy({ bindings: [{ role: 'roles/storage.objectViewer', members: ['allUsers'] }] });",
    "const images = BlobServiceClient.fromConnectionString('').getContainerClient('static');",
    "images.create({ access: 'container' });",
  ].join('\n');
  const findings = findingsOf(ruleId, source, stubs);
  assert.equal(findings.length, 2);
  assert.ok(findings.every((finding) => finding.contextualReason));
});

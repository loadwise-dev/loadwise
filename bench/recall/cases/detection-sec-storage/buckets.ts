// Bucket setup across storage SDKs: some calls open data to everyone, others keep it private.
import { S3Client, PutBucketAclCommand, PutBucketPolicyCommand } from '@aws-sdk/client-s3';
import { Storage } from '@google-cloud/storage';
import { BlobServiceClient } from '@azure/storage-blob';
import * as Minio from 'minio';

const s3 = new S3Client();
const storage = new Storage();
const blobs = BlobServiceClient.fromConnectionString(process.env.AZURE_STORAGE ?? '');
const minio = new Minio.Client({ endPoint: 'minio.internal' });
const publicPolicy = { Statement: [{ Effect: 'Allow', Principal: '*', Action: 's3:GetObject' }] };
const vpcOnlyPolicy = {
  Statement: [
    {
      Effect: 'Allow',
      Principal: '*',
      Action: 's3:GetObject',
      Condition: { StringEquals: { 'aws:SourceVpce': 'vpce-1' } },
    },
  ],
};

export async function setUpReports() {
  await s3.send(new PutBucketAclCommand({ Bucket: 'reports', ACL: 'public-read' })); // expect: storage-object-public-acl
  await s3.send(new PutBucketAclCommand({ Bucket: 'reports', ACL: 'private' })); // clean: storage-object-public-acl
  await s3.send(new PutBucketPolicyCommand({ Bucket: 'reports', Policy: JSON.stringify(publicPolicy) })); // expect: storage-object-public-acl
  await s3.send(new PutBucketPolicyCommand({ Bucket: 'reports', Policy: JSON.stringify(vpcOnlyPolicy) })); // clean: storage-object-public-acl
}

export async function shareInvoice(name: string) {
  await storage.bucket('invoices').file(name).makePublic(); // expect: storage-object-public-acl
  const invoices = blobs.getContainerClient('invoices');
  await invoices.createIfNotExists({ access: 'container' }); // expect: storage-object-public-acl
  await invoices.createIfNotExists(); // clean: storage-object-public-acl
}

export async function openExports() {
  await minio.setBucketPolicy('exports', JSON.stringify(publicPolicy)); // expect: storage-object-public-acl
  await minio.setBucketPolicy('exports', JSON.stringify(vpcOnlyPolicy)); // clean: storage-object-public-acl
}

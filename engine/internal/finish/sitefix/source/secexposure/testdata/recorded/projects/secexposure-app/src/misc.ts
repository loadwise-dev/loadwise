import { ValidationPipe } from '@nestjs/common';
import { ApolloServer } from '@apollo/server';
import { PutObjectCommand } from '@aws-sdk/client-s3';
import libxmljs from 'libxmljs';

export function createPipe() {
  const a = new ValidationPipe();
  const b = new ValidationPipe({ transform: true });
  const c = new ValidationPipe({ whitelist: false });
  return [a, b, c];
}

export function createApollo(typeDefs: string, resolvers: Record<string, unknown>) {
  return new ApolloServer({ typeDefs, resolvers, introspection: true });
}

export function uploadPublic(bucket: string, key: string) {
  return new PutObjectCommand({ Bucket: bucket, Key: key, ACL: 'public-read' });
}

export function parseXml(xml: string) {
  return libxmljs.parseXml(xml, { noent: true });
}

export function logSecret(password: string) {
  console.log(password);
  console.log({ password });
  console.log({ pass: password });
}

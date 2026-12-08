import Fastify from 'fastify';
import mercurius from 'mercurius';

declare const schema: string;

const app = Fastify();
app.register(mercurius, { schema, allowBatchedQueries: true }); // expect: graphql-batching-unbounded

const admin = Fastify();
admin.register(mercurius, { schema, allowBatchedQueries: true, queryDepth: 7 }); // clean: graphql-batching-unbounded

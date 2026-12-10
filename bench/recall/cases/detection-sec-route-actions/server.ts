import Fastify from 'fastify';
import mercurius from 'mercurius';

declare const schema: string;

const app = Fastify();
app.register(mercurius, { schema, allowBatchedQueries: true }); // expect: graphql-batching-unbounded

const admin = Fastify();
admin.register(mercurius, { schema, allowBatchedQueries: true, queryDepth: 7 }); // clean: graphql-batching-unbounded

const plugin = mercurius;
const rules = [];
const options = { schema, allowBatchedQueries: true, validationRules: rules };
const gateway = Fastify();
gateway.register(plugin, options); // expect: graphql-batching-unbounded

const bounded = Fastify();
bounded.register(plugin, { schema, allowBatchedQueries: true, queryDepth: 7 }); // clean: graphql-batching-unbounded

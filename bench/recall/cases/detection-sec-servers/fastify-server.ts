// Fastify API server: no header or compression plugin is registered anywhere in the project.
import Fastify from 'fastify';
import { buildServer } from './server-factory.js';

const app = Fastify({ logger: true });
app.get('/health', async () => ({ ok: true }));
await app.listen({ port: 3000 }); // expect: express-missing-helmet expect: express-missing-compression

// A project factory is not the fastify package, so its listen() is not recognized.
const internal = buildServer();
await internal.listen({ port: 3001 }); // clean: express-missing-helmet clean: express-missing-compression

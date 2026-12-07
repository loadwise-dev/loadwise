// The same API deployed to Workers: the runtime serves the exported app, so there is no start call.
import { Hono } from 'hono';

const worker = new Hono();
worker.get('/', (c) => c.text('ok'));
export default worker; // clean: express-missing-helmet clean: express-missing-compression

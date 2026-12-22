import { type IncomingMessage } from 'node:http';
import type { Request } from 'express';
function compare(req: Request, secret: string) { return req.headers.signature === secret; }
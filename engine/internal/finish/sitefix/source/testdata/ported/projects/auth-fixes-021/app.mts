import 'node:crypto';
import type { Request } from 'express';
function loose(req: Request, secret: string) { return req.headers.signature == secret; }
function coercion(req: Request, secret: string) { return req.body.signature === secret; }
function mixed(req: Request, secret: string | undefined) { return req.headers.signature === secret; }
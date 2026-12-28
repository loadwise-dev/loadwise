import { createReadStream, createWriteStream } from 'node:fs';
import { Transform } from 'node:stream';
import type { Request, Response } from 'express';

export async function copyFile(src: string, dst: string): Promise<void> {
  const upper = new Transform();
  createReadStream(src).pipe(upper).pipe(createWriteStream(dst));
}

export async function listItems(req: Request, res: Response): Promise<void> {
  const page = Number(req.query.page);
  const limit = parseInt(req.query.limit as string, 10);
  res.json({ page, limit });
}

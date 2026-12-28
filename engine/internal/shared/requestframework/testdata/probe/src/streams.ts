import fs from 'fs';

declare const app: { get(path: string, handler: (req: any, res: any) => void): void };
declare function openStream(): Promise<fs.ReadStream>;
declare function log(value: unknown): void;
const disconnect = (target: any, destroy: () => void) => {
  target.on('close', () => destroy());
};
function disconnectDeclared(target: any, destroy: () => void) {
  target.once('aborted', () => {
    log(1);
    destroy();
  });
}

app.get('/s1', (req, res) => {
  const stream = fs.createReadStream('x');
  req.once('close', () => stream.destroy());
  stream.on('error', () => {});
  stream.pipe(res);
});

app.get('/s2', async (req, res) => {
  const stream = await openStream();
  res.once('close', () => {
    stream.destroy();
  });
  stream.pipe(res);
});

app.get('/s3', (req, res) => {
  const stream = fs.createReadStream('x');
  stream.pipe(res);
});

app.get('/s4', (req, res) => {
  const stream = fs.createReadStream('x');
  disconnect(req, () => stream.destroy());
  stream.pipe(res);
});

app.get('/s5', (req, res) => {
  const stream = fs.createReadStream('x');
  req.once('aborted', () => stream.destroy());
  stream.pipe(res).on('x', () => {});
});

app.get('/s6', (req, res) => {
  const stream = fs.createReadStream('x');
  disconnectDeclared(res, () => stream.destroy());
  stream.on('data', () => {});
  stream.pipe(res);
});

app.get('/s7', (req, res) => {
  const stream = fs.createReadStream('x');
  res.once('aborted', () => stream.destroy());
  stream.pipe(res);
});

app.get('/s8', (req, res) => {
  const stream = fs.createReadStream('x');
  req.once('close', () => stream?.destroy());
  const other = stream;
  stream.pipe(res);
});

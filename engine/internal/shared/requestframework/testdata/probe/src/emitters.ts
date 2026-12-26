import { spawn, exec } from 'child_process';
import { EventEmitter } from 'events';

declare const app: { get(path: string, handler: (req: any, res: any) => void): void };
declare function keep(value: unknown): void;
declare function register(value: unknown): void;
const shared = new EventEmitter();

app.get('/a', (req, res) => {
  const child = spawn('ls');
  child.on('exit', () => {});
  child.stdout.on('data', (chunk: unknown) => res.write(chunk));
  child.stderr.pipe(res);
});

app.get('/b', (req, res) => {
  const job = new EventEmitter();
  job.on('done', () => {});
  job.once('x', () => {});
  const leaked = job;
  keep(leaked);
});

app.get('/c', (req, res) => {
  const child = spawn('ls');
  child.on('exit', () => {});
  register(child);
});

app.get('/d', (req, res) => {
  shared.on('x', () => {});
  const wrapper = new EventEmitter();
  wrapper.on('x', () => {}).on('y', () => {});
  const inner = wrapper.on('z', () => {});
  keep(inner);
});

app.get('/e', (req, res) => {
  const child = exec('x');
  child.stdout!.on('d', () => {});
  child.stdin!.on('x', () => {}).on('y', () => {});
  child.on('x', () => {}).on('y', () => {});
  child.kill();
  const read = () => child.stdout!.on('q', () => {});
  keep(read);
});

app.get('/f', (req, res) => {
  let reassigned = new EventEmitter();
  reassigned.on('x', () => {});
  const typed = new EventEmitter() as EventEmitter;
  typed.on('x', () => {});
  const viaArrow = () => typed.on('x', () => {});
  viaArrow();
});

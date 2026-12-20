declare function fetchUrl(a: unknown, b?: unknown): Promise<void>;
declare const req: any, res: any, reply: any, ctx: any, app: any, Model: any, repo: any, em: any, db: any;

function handler(req: any, res: any) {
  const target = req.query.next;
  const quoted = req.query['a.b'];
  const tpl = req.query[`tpl`];
  const dynamic = req.query[target];
  const deep = (req.body as any)!.user.name;
  const optional = req?.query?.page;
  if (normalize(req)) return;
  Object.assign(req.query, { next: '/' });
  new Wrapper(req.body);
  merge(req.query.filters, {});
  res.status(302).redirect(target);
  res.set('x', 'y').header('a', 'b').send(target);
  this.res.redirect(target);
  reply.code(200).type('text/plain').send('ok');
  (res as any).redirect(quoted);
  other.status(200).json({});
  ctx.redirect(target);
  context.get('x');
  c.redirect(target);
  foo().redirect('/');
  fetchUrl({ url: target, method: 'GET' });
  fetchUrl({ url, 'host': h, ['computed']: 1, ...spread });
  fetchUrl({ url: (target as string), frozen: target satisfies string });
  fetchUrl(({ url: 1 }));
  fetchUrl(123);
  promise.then(handlerFn).catch(onError);
  repo.find({ organizationId: orgId });
  repo.find({ 'organizationId': 1, organizationId2: 2 });
  repo.find({ organizationId: 1, organizationId: 2 });
  repo.find({ ...filters });
  repo.find({ __proto__: {}, a: 1 });
  repo.find({ [Op.and]: [], [`tpl`]: 1 });
  repo.find({
    m() {
      return 1;
    },
  });
  repo.find({
    get g() {
      return 1;
    },
    a: 1,
  });
  repo['find']({ a: 1 });
  repo[`find`]({ a: 1 });
  repo[method]({ a: 1 });
  repo.a.b.c.populate('x').lean().exec();
  (Model.find({})).populate('a')['lean']().exec();
  (Model.find({}) as any)!.sort('x').limit(1);
  Model.find({}).count;
  Model.find({})[key]();
  Model.find({}).populate;
  Model.find<any>({ a: 1 });
  em.find(Invoice, { orgId });
  em.find('Invoice', {});
  em.find(Missing, {});
  em.find(Invoice, {});
  em.find(imported, {});
  em.find(Invoice as any, {});
  em.find(Anon, {});
  db.aggregate([{ $match: { orgId } }, { $lookup: {} }]);
  db.aggregate([]);
  db.aggregate([, { $match: {} }]);
  db.aggregate([{ $match: {}, $limit: 1 }]);
  db.aggregate([...stages]);
  db.insertMany([{ orgId }, { orgId }]);
  db.insertMany({ orgId });
  db.create({ orgId }, { orgId });
  db.create();
  db.updateOne({ orgId }, { $set: { name: 1 }, $rename: { a: 'b', c: orgId } });
  db.updateOne({ orgId }, { name: 1 });
  db.updateOne({ orgId }, { $set: { orgId: x }, $setOnInsert: { orgId: y }, $unset: { z: '' } });
  db.updateOne({ orgId }, { $rename: { a: `orgId` } });
  db.replaceOne({ orgId }, { orgId });
  db.distinct('field', { orgId });
  db.estimatedDocumentCount();
  db.find({ $and: [{ orgId }, { x: 1 }], $or: [{ orgId }, { orgId }] });
  db.find({ $or: [] });
  db.find({ orgId: { $eq: x } });
  db.find({ 'a.orgId': 1 });
}

import { imported } from './imported';
class Invoice {}
abstract class Anon {
  abstract m(): void;
}
const arrow = (x: any) => x.find({});
const arrowBlock = (x: any) => {
  x.find({});
};
function overload(x: string): void;
function overload(x: number): void;
function overload(x: any) {
  x.find({});
}
interface Shape {
  method(call: any): void;
}
declare function declared(): void;
const objectWithMethods = {
  method(r: any) {
    r.find({});
  },
  get accessor() {
    return fetchUrl(1);
  },
};
class Svc {
  constructor(private repo: any) {
    repo.find({});
  }
  run() {
    this.repo.find({ a: 1 });
  }
  static {
    staticCall({});
  }
  field = fetchUrl({ url: 1 });
}
const top = fetchUrl({ url: 2 });
const constValue = 1;
let letValue = 2;
var varValue = 3;
for (const loopConst of []) {
  loopConst;
}
try {
} catch (caught) {
  caught;
}

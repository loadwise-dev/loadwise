import { randomUUID } from 'crypto';

declare function claim(key: unknown, field?: string): void;
declare function makeEvent(): { id: string };
declare const app: { post(path: string, handler: (req: any, res: any) => void): void };

app.post('/w', async (req, res) => {
  const body = req.body;
  const event = await req.json();
  const made = makeEvent();
  const wrapped = { id: randomUUID(), other: body.id };
  const spreadObject = { ...body, local: 1 };
  const header = req.headers.get('x-id');
  const params = req.params.id;
  const viaMethod = (await req.formData()).get('id');
  let mutable = req.body;
  const fallback = body.id ?? randomUUID();
  const both = body.id || event.id;
  const nested = { inner: { id: body.id }, id: body.id };
  claim(body.eventId);
  claim(event.id);
  claim(made.id);
  claim(wrapped, 'id');
  claim(wrapped, 'other');
  claim(spreadObject, 'id');
  claim(spreadObject, 'local');
  claim(header);
  claim(params);
  claim(viaMethod);
  claim(mutable.id);
  claim(fallback);
  claim(both);
  claim(nested, 'id');
  claim(nested, 'inner');
  claim(req.query.id, 'x');
  claim(req.get('id'));
  claim(req.json().id);
});

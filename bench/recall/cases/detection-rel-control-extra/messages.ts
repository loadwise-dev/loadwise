interface Message {
  subject: string;
}

declare function isMessage(value: unknown): value is Message;

export function readMessage(raw: string) {
  const message = JSON.parse(raw) as Message; // expect: unchecked-json-cast
  return message.subject.trim();
}

export function readValidatedMessage(raw: string) {
  const message: unknown = JSON.parse(raw); // clean: unchecked-json-cast
  if (!isMessage(message)) throw new Error('Missing subject');
  return message.subject.trim();
}

export function recipient(req, res) {
  res.send(req.body.user.email); // expect: unguarded-boundary-access
}

export function recipientWithFallback(req, res) {
  res.send(req.body?.user?.email ?? ''); // clean: unguarded-boundary-access
}

import jwt from 'jsonwebtoken';

export function issueToken(userId: string, secret: string) {
  const a = jwt.sign({ sub: userId }, secret);
  const b = jwt.sign({ sub: userId }, secret, { issuer: 'app' });
  const c = jwt.sign(userId, secret);
  return { a, b, c };
}

export function verifyToken(token: string, secret: string) {
  return jwt.verify(token, secret, { algorithms: ['HS256', 'none'] });
}

// Passport strategies for the API. Each must pin the algorithms the issuer signs with.
import { ExtractJwt, Strategy } from 'passport-jwt';

const jwtFromRequest = ExtractJwt.fromAuthHeaderAsBearerToken();
const publicKey = process.env.JWT_PUBLIC_KEY ?? '';

function toUser(payload: { sub: string }, done: (error: unknown, user?: unknown) => void) {
  done(null, { id: payload.sub });
}

export const apiStrategy = new Strategy({ jwtFromRequest, secretOrKey: publicKey }, toUser); // expect: jwt-verify-without-algorithms

export const partnerStrategy = new Strategy({ jwtFromRequest, secretOrKey: publicKey, algorithms: ['RS256'] }, toUser); // clean: jwt-verify-without-algorithms

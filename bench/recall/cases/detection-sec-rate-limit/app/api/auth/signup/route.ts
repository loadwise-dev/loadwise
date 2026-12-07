// Next.js signup route handler, limited per client address with @upstash/ratelimit.
import { Ratelimit } from '@upstash/ratelimit';

declare const redis: unknown;
declare function createAccount(email: string, password: string): Promise<string>;

const ratelimit = new Ratelimit({ redis, limiter: Ratelimit.slidingWindow(5, '1 m') });

// clean-next: auth-route-without-rate-limit
export async function POST(request: Request) {
  const { success } = await ratelimit.limit(request.headers.get('x-forwarded-for') ?? 'anonymous');
  if (!success) return new Response('Too many attempts', { status: 429 });
  const { email, password } = await request.json();
  return Response.json({ id: await createAccount(String(email), String(password)) });
}

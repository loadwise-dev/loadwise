// Next.js login route handler. Each credential route must limit attempts per client.
declare function verifyPassword(email: string, password: string): Promise<boolean>;

export async function GET() {
  return new Response('Use POST to sign in.');
}

// expect-next: auth-route-without-rate-limit
export async function POST(request: Request) {
  const { email, password } = await request.json();
  const valid = await verifyPassword(String(email), String(password));
  return Response.json({ ok: valid }, { status: valid ? 200 : 401 });
}

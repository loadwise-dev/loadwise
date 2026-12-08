// An Expo Router API route runs on the server, where the whole environment is available.
export async function POST(request: Request) {
  const body = await request.json();
  const secret = process.env.STRIPE_SECRET_KEY; // clean: expo-env-missing-prefix
  return Response.json({ ok: Boolean(secret && body) });
}

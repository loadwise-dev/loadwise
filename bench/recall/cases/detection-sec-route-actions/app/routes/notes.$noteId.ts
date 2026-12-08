import { redirect } from '@remix-run/node';
import type { ActionFunctionArgs, LoaderFunctionArgs } from '@remix-run/node';

declare const prisma: any;
declare function requireUserId(request: Request): Promise<string>;

// The loader check does not protect the action: a POST reaches the action directly.
export async function loader({ request }: LoaderFunctionArgs) {
  return requireUserId(request);
}

// expect-next: server-action-missing-auth
export async function action({ params }: ActionFunctionArgs) {
  await prisma.note.delete({ where: { id: params.noteId } });
  return redirect('/notes');
}

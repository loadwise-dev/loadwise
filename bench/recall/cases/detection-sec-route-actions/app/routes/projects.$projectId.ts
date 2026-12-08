import { redirect } from '@remix-run/node';
import type { ActionFunctionArgs } from '@remix-run/node';

declare const prisma: any;
declare function requireUserId(request: Request): Promise<string>;

// clean-next: server-action-missing-auth
export async function action({ request, params }: ActionFunctionArgs) {
  const userId = await requireUserId(request);
  await prisma.project.delete({ where: { id: params.projectId, ownerId: userId } });
  return redirect('/projects');
}

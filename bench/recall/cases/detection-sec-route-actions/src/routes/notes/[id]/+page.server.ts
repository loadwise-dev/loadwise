import { redirect } from '@sveltejs/kit';

declare const prisma: any;

export const actions = {
  // expect-next: server-action-missing-auth
  delete: async ({ params }) => {
    await prisma.note.delete({ where: { id: params.id } });
  },
  // clean-next: server-action-missing-auth
  archive: async ({ params, locals }) => {
    if (!locals.user) redirect(303, '/login');
    await prisma.note.update({ where: { id: params.id }, data: { archived: true } });
  },
};

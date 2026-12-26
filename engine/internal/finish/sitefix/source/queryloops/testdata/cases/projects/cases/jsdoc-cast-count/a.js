export async function run() {
  return /** @type {any[]} */ (await prisma.user.findMany()).length;
}

export async function run(options: object) {
  return (await prisma.user.count({ ...options })) > 0;
}

export async function run() {
  const none = (await prisma.user.count()) === 0;
  return none;
}

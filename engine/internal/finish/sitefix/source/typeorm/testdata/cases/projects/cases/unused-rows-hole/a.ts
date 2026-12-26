export async function run() {
  const [, total] = await users.findAndCount({ take: 5 });
  return total;
}

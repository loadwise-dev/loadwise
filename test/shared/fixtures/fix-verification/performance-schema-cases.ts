// Performance fix samples whose fix edits schema.prisma rather than TypeScript; the rescan of
// verifyFix reads the edited schema.
import type { FixVerificationCase } from '../../fix-verification-cases.js';

const prismaClient = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': `type Args = { where?: object; orderBy?: object; take?: number };
export interface OrderDelegate { findMany(args?: Args): Promise<unknown[]> }
export interface UserDelegate { findFirst(args?: Args): Promise<unknown> }
export declare class PrismaClient { order: OrderDelegate; user: UserDelegate }`,
};
const datasource = `datasource db {
  provider = "postgresql"
  url      = env("DATABASE_URL")
}
`;
const shopSchema = `${datasource}
model User {
  id     String  @id
  email  String
  orders Order[]
}

model Order {
  id         String    @id
  customerId String
  customer   User      @relation(fields: [customerId], references: [id])
  couponCode String?
  totalEGP   Int
  paidAt     DateTime?

  @@index([customerId])
  @@map("orders")
}
`;

function prismaSample(ruleId: string, body: string, schema = shopSchema): FixVerificationCase {
  return {
    ruleId,
    files: {
      'package.json': '{}',
      'prisma/schema.prisma': schema,
      ...prismaClient,
      'src/queries.ts': `import { PrismaClient } from '@prisma/client';\ndeclare const prisma: PrismaClient;\n${body}`,
    },
  };
}

const performanceSchemaCases: FixVerificationCase[] = [
  prismaSample(
    'index-missing-filter',
    'export function byTotal(total: number) {\n  return prisma.order.findMany({ where: { totalEGP: total } });\n}\n',
  ),
  prismaSample(
    'index-missing-order',
    "export function latestPaid() {\n  return prisma.order.findMany({ orderBy: { paidAt: 'desc' }, take: 5 });\n}\n",
  ),
  prismaSample(
    'index-unusable-pattern',
    'export function byCoupon(q: string) {\n  return prisma.order.findMany({ where: { couponCode: { contains: q } } });\n}\n',
  ),
  prismaSample(
    'index-unusable-expression',
    "export function byEmail(email: string) {\n  return prisma.user.findFirst({ where: { email: { equals: email, mode: 'insensitive' } } });\n}\n",
  ),
  prismaSample(
    'index-missing-foreign-key',
    'export const ready = true;\n',
    shopSchema.replace('  @@index([customerId])\n', ''),
  ),
  prismaSample(
    'index-redundant-prefix',
    'export const ready = true;\n',
    `${datasource}
model Member {
  tenantId String
  userId   String
  @@id([tenantId, userId])
  @@index([tenantId])
}
`,
  ),
];

export { performanceSchemaCases };

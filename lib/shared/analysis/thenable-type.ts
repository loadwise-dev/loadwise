import type { CheckerAdapter, TypeAdapter } from '../types.js';

// typescript-eslint's no-floating-promises test, by type rather than by name: every member of the type
// has a `then` and awaiting it yields something else, so a Prisma or Knex thenable counts and `any` does not.
export function isThenableType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const members = unionMembers(type);
  return members.length > 0 && members.every((member) => isThenableMember(member, checker));
}

// A security guard must have finished before the value it checks is used, so a result that is only
// sometimes a promise, such as `boolean | Promise<boolean>`, is as untrustworthy as one that always is.
export function mayBeThenableType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  return unionMembers(type).some((member) => isThenableMember(member, checker));
}

function unionMembers(type: TypeAdapter): readonly TypeAdapter[] {
  return type.isUnion() ? (type.types ?? []) : [type];
}

function isThenableMember(member: TypeAdapter, checker: CheckerAdapter): boolean {
  if (!member.getProperty('then')) return false;
  const awaited = checker.getAwaitedType(member);
  return awaited !== undefined && awaited !== member;
}

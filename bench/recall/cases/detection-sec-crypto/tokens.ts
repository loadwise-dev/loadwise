// Ids and one-time codes for the invitation flow. Codes must be unguessable; ids only unique.
import { nanoid, customAlphabet } from 'nanoid/non-secure';
import shortid from 'shortid';

const digits = customAlphabet('0123456789', 6);

export function createInvitation(email: string) {
  const invitationId = nanoid(); // clean: insecure-random-for-secret
  const inviteCode = digits(); // expect: insecure-random-for-secret
  return { invitationId, inviteCode, email };
}

export function createShareLink(documentId: string) {
  const slug = shortid.generate(); // clean: insecure-random-for-secret
  const accessToken = shortid.generate(); // expect: insecure-random-for-secret
  return { slug, accessToken, documentId };
}

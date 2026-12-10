import type { Provider } from './notification-loops.js';

// Transactional email APIs. Resend and Postmark batch calls take a full payload per message, so
// they fit any loop. Mailgun batches one message to many recipients and varies it only through
// recipient variables, so whether it fits depends on how much the content differs.
export const EMAIL_API_PROVIDERS: readonly Provider[] = [
  {
    label: 'Resend email',
    packages: ['resend/'],
    // `create` is an alias of `send`; other Resend resources (broadcasts, events) reuse both names.
    methods: new Set(['send', 'create']),
    owners: new Set(['Emails']),
    batch: '`resend.batch.send(emails)` (up to 100 emails per call)',
    level: 'default',
  },
  {
    label: 'Postmark email',
    packages: ['postmark/'],
    methods: new Set(['sendEmail', 'sendEmailWithTemplate']),
    batch: '`client.sendEmailBatch(messages)` or `sendEmailBatchWithTemplates(messages)` (up to 500 per call)',
    level: 'default',
  },
  {
    label: 'Mailgun messages.create',
    packages: ['mailgun.js/'],
    methods: new Set(['create']),
    owners: new Set(['MessagesClient', 'IMessagesClient']),
    batch: 'one message to up to 1,000 recipients, with `recipient-variables` for the values that differ per recipient',
    level: 'contextual',
    contextualReason:
      'Mailgun messages.create batches one message to many recipients, so it replaces the loop only when the per-recipient differences fit in `recipient-variables`; messages whose content differs in other ways still need one call each.',
  },
];

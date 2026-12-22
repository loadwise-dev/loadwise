import retry from 'axios-retry';
declare const client: object;
retry(client, { retries: 3 });
retry(client);
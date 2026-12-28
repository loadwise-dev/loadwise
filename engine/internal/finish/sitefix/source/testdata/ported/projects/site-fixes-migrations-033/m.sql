SET lock_timeout = '5s';
BEGIN;
CREATE UNIQUE INDEX users_email_idx ON users (email);
COMMIT;

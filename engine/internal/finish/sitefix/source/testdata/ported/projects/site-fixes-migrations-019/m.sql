SET lock_timeout = '5s';
ALTER TABLE orders ALTER COLUMN total TYPE bigint USING total::bigint;

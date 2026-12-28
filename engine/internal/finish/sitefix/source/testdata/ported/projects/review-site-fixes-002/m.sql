SET lock_timeout = '5s';
ALTER TABLE t ADD COLUMN c int DEFAULT random() CHECK (c IS NOT NULL) NOT NULL;
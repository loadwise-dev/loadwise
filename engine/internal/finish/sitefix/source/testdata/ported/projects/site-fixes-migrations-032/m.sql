SET lock_timeout = '5s';
ALTER TABLE orders ADD COLUMN qty int DEFAULT 1 CHECK (qty > 0);

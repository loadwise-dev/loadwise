SET lock_timeout = '5s';
ALTER TABLE orders ADD COLUMN customer_id bigint DEFAULT 1 REFERENCES customers(id);

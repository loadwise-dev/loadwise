CREATE TABLE orders (id int primary key, tenant_id int, status text);
CREATE INDEX a_idx ON orders (tenant_id);
CREATE INDEX ab_idx ON orders (tenant_id, status);

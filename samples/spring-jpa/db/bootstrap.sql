CREATE ROLE shop_owner LOGIN PASSWORD 'shop_owner';
CREATE ROLE shop_app LOGIN PASSWORD 'shop_app';
ALTER SCHEMA public OWNER TO shop_owner;

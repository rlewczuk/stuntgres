CREATE ROLE shop_owner LOGIN PASSWORD 'owner-secret';
CREATE ROLE shop_app LOGIN PASSWORD 'app-secret';
ALTER SCHEMA public OWNER TO shop_owner;
GRANT USAGE ON SCHEMA public TO shop_app;

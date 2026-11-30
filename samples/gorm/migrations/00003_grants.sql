-- +goose Up
GRANT SELECT, INSERT, UPDATE ON customers TO shop_app;
GRANT SELECT, INSERT, UPDATE ON products TO shop_app;
GRANT SELECT, INSERT, UPDATE ON orders TO shop_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON order_lines TO shop_app;

-- +goose Down
REVOKE ALL ON customers, products, orders, order_lines FROM shop_app;

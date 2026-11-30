"""Database access of the shop.

This module imports no database driver: it works with any connection that behaves like
a psycopg 3 connection. Production passes a psycopg connection (see __main__.py), the
tests pass a stuntgres one (see tests/conftest.py).
"""


class UnknownProduct(Exception):
    pass


class InsufficientStock(Exception):
    pass


class Store:
    def __init__(self, conn):
        self.conn = conn

    def add_product(self, sku, name, price_cents, stock):
        row = self.conn.execute(
            "INSERT INTO products (sku, name, price_cents, stock)"
            " VALUES (%s, %s, %s, %s) RETURNING id",
            (sku, name, price_cents, stock),
        ).fetchone()
        return row[0]

    def stock(self, sku):
        row = self.conn.execute(
            "SELECT stock FROM products WHERE sku = %s", (sku,)
        ).fetchone()
        if row is None:
            raise UnknownProduct(sku)
        return row[0]

    def place_order(self, customer, lines):
        """Create an order from (sku, quantity) pairs; all or nothing."""
        with self.conn.transaction():
            order_id = self.conn.execute(
                "INSERT INTO orders (customer) VALUES (%s) RETURNING id", (customer,)
            ).fetchone()[0]
            for sku, quantity in lines:
                product = self.conn.execute(
                    "SELECT id, price_cents, stock FROM products"
                    " WHERE sku = %s FOR UPDATE",
                    (sku,),
                ).fetchone()
                if product is None:
                    raise UnknownProduct(sku)
                product_id, price_cents, stock = product
                if stock < quantity:
                    raise InsufficientStock(sku)
                self.conn.execute(
                    "UPDATE products SET stock = stock - %s WHERE id = %s",
                    (quantity, product_id),
                )
                self.conn.execute(
                    "INSERT INTO order_lines (order_id, product_id, quantity, price_cents)"
                    " VALUES (%s, %s, %s, %s)",
                    (order_id, product_id, quantity, price_cents),
                )
        return order_id

    def order_total(self, order_id):
        return self.conn.execute(
            "SELECT coalesce(sum(quantity * price_cents), 0)::bigint"
            " FROM order_lines WHERE order_id = %s",
            (order_id,),
        ).fetchone()[0]

    def order_count(self):
        return self.conn.execute("SELECT count(*) FROM orders").fetchone()[0]

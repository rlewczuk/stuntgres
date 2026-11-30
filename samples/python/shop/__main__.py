"""Production entry point: the same Store over psycopg and a real PostgreSQL server."""

import os
import uuid

import psycopg

from shop.store import Store


def main():
    with psycopg.connect(os.environ["DATABASE_URL"], autocommit=True) as conn:
        store = Store(conn)
        sku = f"demo-{uuid.uuid4()}"
        store.add_product(sku, "Demo pen", 150, 10)
        order_id = store.place_order("demo@example.com", [(sku, 3)])
        print(f"order {order_id}: total {store.order_total(order_id)} cents")


main()

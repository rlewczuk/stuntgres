import pytest
import stuntgres

from shop.store import InsufficientStock, Store, UnknownProduct


def test_place_order_takes_stock_and_sums_total(store):
    store.add_product("pen", "Pen", 150, 10)
    store.add_product("ink", "Ink", 499, 5)

    order_id = store.place_order("ann@example.com", [("pen", 3), ("ink", 1)])

    assert store.order_total(order_id) == 3 * 150 + 499
    assert store.stock("pen") == 7
    assert store.stock("ink") == 4


def test_failed_order_is_rolled_back_completely(store):
    store.add_product("pen", "Pen", 150, 10)
    store.add_product("ink", "Ink", 499, 1)

    with pytest.raises(InsufficientStock):
        store.place_order("ann@example.com", [("pen", 3), ("ink", 2)])

    assert store.stock("pen") == 10
    assert store.order_count() == 0


def test_unknown_product(store):
    with pytest.raises(UnknownProduct):
        store.place_order("ann@example.com", [("nothing", 1)])
    assert store.order_count() == 0


def test_duplicate_sku_is_rejected_by_the_database(store):
    store.add_product("pen", "Pen", 150, 10)

    with pytest.raises(stuntgres.errors.UniqueViolation) as caught:
        store.add_product("pen", "Another pen", 99, 1)

    assert caught.value.sqlstate == "23505"
    assert caught.value.diag.constraint_name == "products_sku_key"


def test_negative_price_violates_check_constraint(store):
    with pytest.raises(stuntgres.errors.CheckViolation):
        store.add_product("pen", "Pen", -1, 10)


def test_connections_to_one_conninfo_share_data(conninfo, store):
    store.add_product("pen", "Pen", 150, 10)

    with stuntgres.connect(conninfo) as other:
        assert Store(other).stock("pen") == 10


def test_every_test_starts_with_an_empty_database(store):
    with pytest.raises(UnknownProduct):
        store.stock("pen")

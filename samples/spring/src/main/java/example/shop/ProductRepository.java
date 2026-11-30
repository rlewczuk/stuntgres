package example.shop;

import java.util.Optional;

import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Repository;

@Repository
public class ProductRepository {

    private final JdbcClient jdbc;

    public ProductRepository(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    public long add(String sku, String name, long priceCents, int stock) {
        return jdbc.sql("""
                        INSERT INTO products (sku, name, price_cents, stock)
                        VALUES (:sku, :name, :priceCents, :stock)
                        RETURNING id""")
                .param("sku", sku)
                .param("name", name)
                .param("priceCents", priceCents)
                .param("stock", stock)
                .query(Long.class)
                .single();
    }

    public Optional<Product> find(long id) {
        return jdbc.sql("SELECT id, sku, name, price_cents, stock FROM products WHERE id = :id")
                .param("id", id)
                .query(Product.class)
                .optional();
    }

    /** Takes the quantity from the stock and returns the price, or nothing when it is too low. */
    public Optional<Long> take(long id, int quantity) {
        return jdbc.sql("""
                        UPDATE products SET stock = stock - :quantity
                        WHERE id = :id AND stock >= :quantity
                        RETURNING price_cents""")
                .param("quantity", quantity)
                .param("id", id)
                .query(Long.class)
                .optional();
    }
}

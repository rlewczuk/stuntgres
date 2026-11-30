package example.shop;

import java.util.List;

import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Repository;

@Repository
public class OrderRepository {

    private final JdbcClient jdbc;

    public OrderRepository(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    public long add(long customerId) {
        return jdbc.sql("INSERT INTO orders (customer_id) VALUES (:customerId) RETURNING id")
                .param("customerId", customerId)
                .query(Long.class)
                .single();
    }

    public void addLine(long orderId, long productId, int quantity, long priceCents) {
        jdbc.sql("""
                        INSERT INTO order_lines (order_id, product_id, quantity, price_cents)
                        VALUES (:orderId, :productId, :quantity, :priceCents)""")
                .param("orderId", orderId)
                .param("productId", productId)
                .param("quantity", quantity)
                .param("priceCents", priceCents)
                .update();
    }

    public List<OrderSummary> summaries(String customerEmail) {
        return jdbc.sql("""
                        SELECT o.id, c.email AS customer_email, o.created_at,
                               sum(l.quantity * l.price_cents) AS total_cents
                        FROM orders o
                        JOIN customers c ON c.id = o.customer_id
                        JOIN order_lines l ON l.order_id = o.id
                        WHERE c.email = :email
                        GROUP BY o.id, c.email, o.created_at
                        ORDER BY o.id""")
                .param("email", customerEmail)
                .query(OrderSummary.class)
                .list();
    }
}

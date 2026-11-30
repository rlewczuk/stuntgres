package example.shop;

import java.util.List;

import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;

public interface OrderRepository extends JpaRepository<Order, Long> {

    @Query("""
            select new example.shop.OrderSummary(o.id, o.customer.email, o.createdAt,
                                                 sum(l.quantity * l.priceCents))
            from Order o join o.lines l
            where o.customer.email = :customerEmail
            group by o.id, o.customer.email, o.createdAt
            order by o.id""")
    List<OrderSummary> summaries(String customerEmail);
}

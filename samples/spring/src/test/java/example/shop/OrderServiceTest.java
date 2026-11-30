package example.shop;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.util.List;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;

/** Not transactional: the service's own transaction must commit or roll back. */
@SpringBootTest
class OrderServiceTest extends DatabaseTest {

    @Autowired
    CustomerRepository customers;

    @Autowired
    ProductRepository products;

    @Autowired
    OrderRepository orders;

    @Autowired
    OrderService service;

    @Test
    void placesOrder() {
        long customer = customers.add("buyer@example.com", "Buyer");
        long pen = products.add("PEN-1", "Pen", 250, 10);
        long ink = products.add("INK-1", "Ink", 450, 10);

        long id = service.placeOrder(customer, List.of(new OrderItem(pen, 2), new OrderItem(ink, 1)));

        assertThat(orders.summaries("buyer@example.com")).singleElement().satisfies(order -> {
            assertThat(order.id()).isEqualTo(id);
            assertThat(order.createdAt()).isNotNull();
            assertThat(order.totalCents()).isEqualTo(950);
        });
        assertThat(products.find(pen).orElseThrow().stock()).isEqualTo(8);
    }

    @Test
    void rollsBackWhenStockIsTooLow() {
        long customer = customers.add("unlucky@example.com", "Unlucky");
        long pen = products.add("PEN-2", "Pen", 250, 10);
        long ink = products.add("INK-2", "Ink", 450, 10);

        assertThatThrownBy(() -> service.placeOrder(customer,
                List.of(new OrderItem(pen, 2), new OrderItem(ink, 11))))
                .isInstanceOf(InsufficientStockException.class);

        assertThat(orders.summaries("unlucky@example.com")).isEmpty();
        assertThat(products.find(pen).orElseThrow().stock()).isEqualTo(10);
    }
}

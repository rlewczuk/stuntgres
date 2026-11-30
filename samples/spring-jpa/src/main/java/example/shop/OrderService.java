package example.shop;

import java.util.List;

import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

@Service
public class OrderService {

    private final CustomerRepository customers;
    private final ProductRepository products;
    private final OrderRepository orders;

    public OrderService(CustomerRepository customers, ProductRepository products,
            OrderRepository orders) {
        this.customers = customers;
        this.products = products;
        this.orders = orders;
    }

    @Transactional
    public long placeOrder(long customerId, List<OrderItem> items) {
        Order order = orders.save(new Order(customers.getReferenceById(customerId)));
        for (OrderItem item : items) {
            Product product = products.lock(item.productId())
                    .orElseThrow(() -> new InsufficientStockException(item.productId()));
            product.take(item.quantity());
            order.add(product, item.quantity());
        }
        return order.getId();
    }
}

package example.shop;

import java.util.List;

import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

@Service
public class OrderService {

    private final ProductRepository products;
    private final OrderRepository orders;

    public OrderService(ProductRepository products, OrderRepository orders) {
        this.products = products;
        this.orders = orders;
    }

    @Transactional
    public long placeOrder(long customerId, List<OrderItem> items) {
        long orderId = orders.add(customerId);
        for (OrderItem item : items) {
            long priceCents = products.take(item.productId(), item.quantity())
                    .orElseThrow(() -> new InsufficientStockException(item.productId()));
            orders.addLine(orderId, item.productId(), item.quantity(), priceCents);
        }
        return orderId;
    }
}

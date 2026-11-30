package example.shop;

import java.util.List;
import java.util.UUID;

import org.springframework.boot.ApplicationArguments;
import org.springframework.boot.ApplicationRunner;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.stereotype.Component;

@Component
@ConditionalOnProperty("shop.demo")
class DemoRunner implements ApplicationRunner {

    private final CustomerRepository customers;
    private final ProductRepository products;
    private final OrderRepository orders;
    private final OrderService orderService;

    DemoRunner(CustomerRepository customers, ProductRepository products,
            OrderRepository orders, OrderService orderService) {
        this.customers = customers;
        this.products = products;
        this.orders = orders;
        this.orderService = orderService;
    }

    @Override
    public void run(ApplicationArguments args) {
        String run = UUID.randomUUID().toString();
        String email = run + "@example.com";
        Customer customer = customers.save(new Customer(email, "Demo"));
        Product product = products.save(new Product("DEMO-" + run, "Demo product", 250, 10));
        orderService.placeOrder(customer.getId(), List.of(new OrderItem(product.getId(), 2)));
        orders.summaries(email).forEach(System.out::println);
    }
}

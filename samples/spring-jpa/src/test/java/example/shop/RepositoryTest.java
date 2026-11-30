package example.shop;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import jakarta.persistence.EntityManager;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.dao.DataIntegrityViolationException;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest
@Transactional
class RepositoryTest extends DatabaseTest {

    @Autowired
    EntityManager entityManager;

    @Autowired
    CustomerRepository customers;

    @Autowired
    ProductRepository products;

    @Autowired
    OrderRepository orders;

    @Test
    void storesCustomers() {
        long id = customers.save(new Customer("ada@example.com", "Ada")).getId();
        entityManager.clear();

        Customer ada = customers.findByEmail("ada@example.com").orElseThrow();
        assertThat(ada.getId()).isEqualTo(id);
        ada.setName("Ada L.");
        entityManager.flush();
        entityManager.clear();

        assertThat(customers.findById(id).orElseThrow().getName()).isEqualTo("Ada L.");
        customers.deleteById(id);
        assertThat(customers.findByEmail("ada@example.com")).isEmpty();
    }

    @Test
    void storesOrderWithLines() {
        Customer customer = customers.save(new Customer("ada@example.com", "Ada"));
        Product pen = products.save(new Product("PEN", "Pen", 100, 5));
        Order order = orders.save(new Order(customer));
        order.add(pen, 3);
        entityManager.flush();
        entityManager.clear();

        Order stored = orders.findById(order.getId()).orElseThrow();
        assertThat(stored.getCreatedAt()).isEqualTo(order.getCreatedAt()).isNotNull();
        assertThat(stored.getLines()).singleElement().satisfies(line -> {
            assertThat(line.getId()).isEqualTo(new OrderLine.Key(order.getId(), pen.getId()));
            assertThat(line.getQuantity()).isEqualTo(3);
        });
    }

    @Test
    void rejectsDuplicateEmail() {
        customers.save(new Customer("ada@example.com", "Ada"));

        assertThatThrownBy(() -> customers.save(new Customer("ada@example.com", "Other")))
                .isInstanceOf(DataIntegrityViolationException.class);
    }

    @Test
    void rejectsNegativeStock() {
        assertThatThrownBy(() -> products.save(new Product("PEN", "Pen", 100, -1)))
                .isInstanceOf(DataIntegrityViolationException.class);
    }
}

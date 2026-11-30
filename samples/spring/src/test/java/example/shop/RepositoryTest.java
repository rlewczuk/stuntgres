package example.shop;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.dao.DataIntegrityViolationException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest
@Transactional
class RepositoryTest extends DatabaseTest {

    @Autowired
    CustomerRepository customers;

    @Autowired
    ProductRepository products;

    @Autowired
    OrderRepository orders;

    @Test
    void storesCustomers() {
        long id = customers.add("ada@example.com", "Ada");

        assertThat(customers.findByEmail("ada@example.com"))
                .contains(new Customer(id, "ada@example.com", "Ada"));
        assertThat(customers.rename(id, "Ada L.")).isTrue();
        assertThat(customers.findByEmail("ada@example.com").orElseThrow().name()).isEqualTo("Ada L.");
        assertThat(customers.delete(id)).isTrue();
        assertThat(customers.findByEmail("ada@example.com")).isEmpty();
    }

    @Test
    void rejectsDuplicateEmail() {
        customers.add("ada@example.com", "Ada");

        assertThatThrownBy(() -> customers.add("ada@example.com", "Other"))
                .isInstanceOf(DuplicateKeyException.class);
    }

    @Test
    void rejectsNegativeStock() {
        assertThatThrownBy(() -> products.add("PEN", "Pen", 100, -1))
                .isInstanceOf(DataIntegrityViolationException.class);
    }

    @Test
    void rejectsUnknownCustomer() {
        assertThatThrownBy(() -> orders.add(-1))
                .isInstanceOf(DataIntegrityViolationException.class);
    }
}

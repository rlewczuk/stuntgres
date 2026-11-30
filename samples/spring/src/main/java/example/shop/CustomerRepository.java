package example.shop;

import java.util.Optional;

import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.GeneratedKeyHolder;
import org.springframework.stereotype.Repository;

@Repository
public class CustomerRepository {

    private final JdbcClient jdbc;

    public CustomerRepository(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    public long add(String email, String name) {
        var keys = new GeneratedKeyHolder();
        jdbc.sql("INSERT INTO customers (email, name) VALUES (:email, :name)")
                .param("email", email)
                .param("name", name)
                .update(keys, "id");
        return keys.getKeyAs(Long.class);
    }

    public Optional<Customer> findByEmail(String email) {
        return jdbc.sql("SELECT id, email, name FROM customers WHERE email = :email")
                .param("email", email)
                .query(Customer.class)
                .optional();
    }

    public boolean rename(long id, String name) {
        return jdbc.sql("UPDATE customers SET name = :name WHERE id = :id")
                .param("name", name)
                .param("id", id)
                .update() == 1;
    }

    public boolean delete(long id) {
        return jdbc.sql("DELETE FROM customers WHERE id = :id").param("id", id).update() == 1;
    }
}

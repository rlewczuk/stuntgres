package example.shop;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.List;

import org.assertj.core.api.ThrowableAssert.ThrowingCallable;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.datasource.SingleConnectionDataSource;

@SpringBootTest
class PrivilegesTest extends DatabaseTest {

    @Autowired
    JdbcClient jdbc;

    @Value("${spring.datasource.url}")
    String url;

    @Test
    void applicationIsNotSuperuser() {
        assertThat(jdbc.sql("SELECT current_user").query(String.class).single()).isEqualTo("shop_app");
        assertThat(jdbc.sql("SELECT rolsuper FROM pg_roles WHERE rolname = current_user")
                .query(Boolean.class).single()).isFalse();
    }

    @Test
    void cannotCreateTables() {
        assertDenied(() -> jdbc.sql("CREATE TABLE evil (id integer)").update());
    }

    @Test
    void cannotDeleteOrders() {
        assertDenied(() -> jdbc.sql("DELETE FROM orders").update());
    }

    @Test
    void cannotReadMigrationHistory() {
        assertDenied(() -> jdbc.sql("SELECT version FROM flyway_schema_history").query().listOfRows());
    }

    @Test
    void ownerRanTheMigrations() throws SQLException {
        try (var postgres = new SingleConnectionDataSource(
                DriverManager.getConnection(url, "postgres", ""), false)) {
            List<String> installedBy = JdbcClient.create(postgres)
                    .sql("SELECT installed_by FROM flyway_schema_history ORDER BY installed_rank")
                    .query(String.class).list();
            assertThat(installedBy).containsExactly("shop_owner", "shop_owner");
        }
    }

    private static void assertDenied(ThrowingCallable statement) {
        assertThatThrownBy(statement).rootCause()
                .isInstanceOfSatisfying(SQLException.class,
                        e -> assertThat(e.getSQLState()).isEqualTo("42501"));
    }
}

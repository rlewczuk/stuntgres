package example.shop;

import java.sql.Connection;

import org.springframework.core.io.FileSystemResource;
import org.springframework.jdbc.datasource.init.ScriptUtils;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;
import org.stuntgres.IsolatedCluster;

/** Gives every Spring test context its own in-process PostgreSQL cluster. */
abstract class DatabaseTest {

    // Spring calls this once per test context, before the context starts. Bootstrap must
    // run before Flyway and the pool connect: stuntgres creates an unknown user as a
    // superuser at its first connection.
    //
    // The cluster is not closed: the cached context and its pool use it until the JVM
    // ends, and its memory goes with the JVM.
    @DynamicPropertySource
    static void database(DynamicPropertyRegistry registry) throws Exception {
        IsolatedCluster cluster = IsolatedCluster.create("shop");
        try (Connection postgres = cluster.connect()) {
            ScriptUtils.executeSqlScript(postgres, new FileSystemResource("db/bootstrap.sql"));
        }
        registry.add("spring.datasource.url", cluster::url);
        registry.add("spring.datasource.driver-class-name", () -> "org.stuntgres.Driver");
        // stuntgres ignores passwords, but Spring must be able to resolve the properties.
        registry.add("spring.datasource.password", () -> "shop_app");
        registry.add("spring.flyway.password", () -> "shop_owner");
    }
}

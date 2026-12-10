package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ConnectionChainTest {
    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(ConnCopyState.class, ConnExtensions.class,
                ConnFactories.class, ConnSettings.class, ConnTxn.class, ConnCore.class,
                Object.class);
        Class<?> current = PgConnection.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }
}

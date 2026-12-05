package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ConnectionChainTest {
    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(ConnFeatures.class, ConnControl.class,
                ConnNotifications.class, ConnCopyState.class, ConnXml.class, ConnLobs.class,
                ConnCalls.class, ConnVersionCheck.class, ConnMetaData.class, ConnExtensions.class, ConnFactories.class,
                ConnArrays.class, ConnValid.class, ConnSettings.class, ConnAutosave.class,
                ConnSavepoints.class, ConnTxnOptions.class, ConnTxn.class, ConnOwnSql.class,
                ConnCore.class, Object.class);
        Class<?> current = PgConnection.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }
}

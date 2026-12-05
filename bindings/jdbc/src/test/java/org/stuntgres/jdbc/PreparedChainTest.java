package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;

import java.lang.reflect.Constructor;
import java.lang.reflect.Modifier;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PreparedChainTest {
    @Test
    void chainOrder() throws NoSuchMethodException {
        List<Class<?>> chain = new ArrayList<>(List.of(PgPreparedStatement.class, PsFeatures.class));
        List<String> features = new ArrayList<>();
        Class<?> parent = PsFeatures.class.getSuperclass();
        while (parent != null && parent != PsMetaData.class) {
            chain.add(parent);
            features.add(parent.getName());
            parent = parent.getSuperclass();
        }
        assertEquals(PsMetaData.class, parent, "PsFeatures must extend the CORE chain");
        if (!features.isEmpty()) {
            assertEquals(List.of("org.stuntgres.jdbc.PsXml", "org.stuntgres.jdbc.PsLobs"), features);
        }
        chain.addAll(List.of(PsMetaData.class, PsBatch.class, PsObjectSetters.class,
                PsStreamSetters.class, PsDateTimeSetters.class, PsBasicSetters.class,
                PsCore.class, PgStatement.class));
        int visibility = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
        int kind = visibility | Modifier.ABSTRACT | Modifier.FINAL;
        for (int i = 0; i < chain.size() - 1; i++) {
            Class<?> stage = chain.get(i);
            assertEquals(chain.get(i + 1), stage.getSuperclass(), stage::getName);
            assertEquals(i == 0 ? Modifier.PUBLIC : Modifier.ABSTRACT,
                    stage.getModifiers() & kind, stage::getName);
            Class<?>[] interfaces = i == 0 || stage == PsCore.class
                    ? new Class<?>[] {PreparedStatement.class} : new Class<?>[0];
            assertArrayEquals(interfaces, stage.getInterfaces(), stage::getName);
            assertEquals(1, stage.getDeclaredConstructors().length, stage::getName);
            Constructor<?> constructor = stage.getDeclaredConstructor(PgConnection.class,
                    String.class, int.class, int.class, int.class, String[].class);
            assertEquals(0, constructor.getModifiers() & visibility, stage::getName);
            assertArrayEquals(new Class<?>[] {SQLException.class},
                    constructor.getExceptionTypes(), stage::getName);
            if (i == 0) {
                assertEquals(0, stage.getDeclaredFields().length, stage::getName);
            }
        }
    }
}

package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;

import java.lang.reflect.Constructor;
import java.lang.reflect.Modifier;
import java.lang.reflect.Type;
import java.sql.CallableStatement;
import java.sql.SQLException;
import java.util.Arrays;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.CallEscape;
import org.stuntgres.testing.UnitTest;

@UnitTest
class CallableChainTest {
    private static final Class<?>[] SQL_EXCEPTION = {SQLException.class};

    @Test
    void chainOrder() throws NoSuchMethodException {
        Class<?>[] chain = {PgCallableStatement.class, CallObjectGetters.class,
            CallBasicGetters.class, CallCore.class, PgPreparedStatement.class};
        int visibility = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
        int kind = visibility | Modifier.ABSTRACT | Modifier.FINAL;
        for (int i = 0; i < chain.length - 1; i++) {
            Class<?> stage = chain[i];
            assertEquals(chain[i + 1], stage.getSuperclass(), stage::getName);
            assertEquals(i == 0 ? Modifier.PUBLIC : Modifier.ABSTRACT,
                    stage.getModifiers() & kind, stage::getName);
            Class<?>[] interfaces = i == 0 || stage == CallCore.class ? new Class<?>[] {CallableStatement.class}
                    : new Class<?>[0];
            assertArrayEquals(interfaces, stage.getInterfaces(), stage::getName);
            assertEquals(1, stage.getDeclaredConstructors().length, stage::getName);
            Constructor<?> constructor = stage.getDeclaredConstructor(PgConnection.class,
                    CallEscape.class, int.class, int.class, int.class);
            assertEquals(0, constructor.getModifiers() & visibility, stage::getName);
            assertArrayEquals(SQL_EXCEPTION, constructor.getExceptionTypes(), stage::getName);
        }
    }

    @Test
    void modeNames() {
        // Recorded from org.postgresql.jdbc.EscapeSyntaxCallMode.of(String) and .value()
        // using the pgjdbc 42.7.13 jar.
        assertArrayEquals(new EscapeSyntaxCallMode[] {EscapeSyntaxCallMode.SELECT,
            EscapeSyntaxCallMode.CALL_IF_NO_RETURN, EscapeSyntaxCallMode.CALL},
                EscapeSyntaxCallMode.values());
        assertEquals("select", EscapeSyntaxCallMode.SELECT.value());
        assertEquals("callIfNoReturn", EscapeSyntaxCallMode.CALL_IF_NO_RETURN.value());
        assertEquals("call", EscapeSyntaxCallMode.CALL.value());
        assertEquals(EscapeSyntaxCallMode.SELECT, EscapeSyntaxCallMode.of("select"));
        assertEquals(EscapeSyntaxCallMode.CALL_IF_NO_RETURN,
                EscapeSyntaxCallMode.of("callIfNoReturn"));
        assertEquals(EscapeSyntaxCallMode.CALL, EscapeSyntaxCallMode.of("call"));
        assertEquals(EscapeSyntaxCallMode.SELECT, EscapeSyntaxCallMode.of("x"));
        assertEquals(EscapeSyntaxCallMode.SELECT, EscapeSyntaxCallMode.of("CALL"));
        assertEquals(EscapeSyntaxCallMode.SELECT, EscapeSyntaxCallMode.of(null));
    }

    private static String[] typeNames(Type[] types) {
        return Arrays.stream(types).map(Type::getTypeName).toArray(String[]::new);
    }
}

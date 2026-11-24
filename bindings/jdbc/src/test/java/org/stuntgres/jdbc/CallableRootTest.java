package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;

import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.lang.reflect.Type;
import java.lang.reflect.TypeVariable;
import java.sql.CallableStatement;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.util.Arrays;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.CallEscape;
import org.stuntgres.testing.UnitTest;

@UnitTest
class CallableRootTest {
    private static final Class<?>[] SQL_EXCEPTION = {SQLException.class};

    @Test
    void rootDeclaresEveryMethod() throws NoSuchMethodException {
        Method[] apiMethods = CallableStatement.class.getDeclaredMethods();
        assertEquals(121, CallableRoot.class.getDeclaredMethods().length);
        assertEquals(8L, Arrays.stream(apiMethods).filter(Method::isDefault).count());
        Method scaledBigDecimal = CallableStatement.class.getDeclaredMethod(
                "getBigDecimal", int.class, int.class);
        int kind = Modifier.PUBLIC | Modifier.ABSTRACT | Modifier.STATIC;
        for (Method api : apiMethods) {
            Class<?>[] parameters = api.getParameterTypes();
            Method method = CallableRoot.class.getDeclaredMethod(api.getName(), parameters);
            assertEquals(Modifier.PUBLIC, method.getModifiers() & kind, api::toString);
            assertFalse(method.isSynthetic(), api::toString);
            assertFalse(method.isBridge(), api::toString);
            assertEquals(api.getReturnType(), method.getReturnType(), api::toString);
            assertArrayEquals(parameters, method.getParameterTypes(), api::toString);
            assertEquals(api.getGenericReturnType().getTypeName(),
                    method.getGenericReturnType().getTypeName(), api::toString);
            assertArrayEquals(typeNames(api.getGenericParameterTypes()),
                    typeNames(method.getGenericParameterTypes()), api::toString);

            TypeVariable<Method>[] apiVariables = api.getTypeParameters();
            TypeVariable<Method>[] methodVariables = method.getTypeParameters();
            assertArrayEquals(typeNames(apiVariables), typeNames(methodVariables), api::toString);
            for (int i = 0; i < apiVariables.length; i++) {
                assertArrayEquals(typeNames(apiVariables[i].getBounds()),
                        typeNames(methodVariables[i].getBounds()), api::toString);
            }

            assertArrayEquals(SQL_EXCEPTION, method.getExceptionTypes(), api::toString);
            boolean deprecated = api.isAnnotationPresent(Deprecated.class);
            assertEquals(api.equals(scaledBigDecimal), deprecated, api::toString);
            assertEquals(deprecated, method.isAnnotationPresent(Deprecated.class), api::toString);
        }

        for (Method api : PreparedStatement.class.getMethods()) {
            Class<?>[] parameters = api.getParameterTypes();
            assertEquals(PgPreparedStatement.class.getMethod(api.getName(), parameters),
                    CallableRoot.class.getMethod(api.getName(), parameters), api::toString);
        }
    }

    @Test
    void chainOrder() throws NoSuchMethodException {
        Class<?>[] chain = {PgCallableStatement.class, CallObjectGetters.class,
            CallBasicGetters.class, CallCore.class, CallableRoot.class, PgPreparedStatement.class};
        int visibility = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
        int kind = visibility | Modifier.ABSTRACT | Modifier.FINAL;
        for (int i = 0; i < chain.length - 1; i++) {
            Class<?> stage = chain[i];
            assertEquals(chain[i + 1], stage.getSuperclass(), stage::getName);
            assertEquals(i == 0 ? Modifier.PUBLIC : Modifier.ABSTRACT,
                    stage.getModifiers() & kind, stage::getName);
            Class<?>[] interfaces = i == 0 ? new Class<?>[] {CallableStatement.class}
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

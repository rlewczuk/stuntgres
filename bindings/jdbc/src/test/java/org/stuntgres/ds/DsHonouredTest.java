package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.jdbc.AutoSave;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DsHonouredTest {
    private record Bean(String property, Class<?> type, Object defaultValue, String... methods) {}

    // Literal property names, defaults and method signatures from CORE §§3.3 and 3.6.
    private static final List<Bean> BEANS = List.of(
        new Bean("allowEncodingChanges", boolean.class, false,
            "getAllowEncodingChanges", "isAllowEncodingChanges", "setAllowEncodingChanges"),
        new Bean("ApplicationName", String.class, "stuntgres JDBC Driver",
            "getApplicationName", "setApplicationName"),
        new Bean("autosave", AutoSave.class, AutoSave.NEVER, "getAutosave", "setAutosave"),
        new Bean("cleanupSavepoints", boolean.class, false,
            "getCleanupSavepoints", "isCleanupSavePoints", "setCleanupSavePoints",
            "setCleanupSavepoints"),
        new Bean("convertBooleanToNumeric", boolean.class, false,
            "getConvertBooleanToNumeric", "setConvertBooleanToNumeric"),
        new Bean("currentSchema", String.class, null, "getCurrentSchema", "setCurrentSchema"),
        new Bean("defaultRowFetchSize", int.class, 0,
            "getDefaultRowFetchSize", "setDefaultRowFetchSize"),
        new Bean("disableColumnSanitiser", boolean.class, false, "getDisableColumnSanitiser",
            "isColumnSanitiserDisabled", "isDisableColumnSanitiser", "setDisableColumnSanitiser"),
        new Bean("escapeSyntaxCallMode", String.class, "select",
            "getEscapeSyntaxCallMode", "setEscapeSyntaxCallMode"),
        new Bean("hideUnprivilegedObjects", boolean.class, false,
            "getHideUnprivilegedObjects", "setHideUnprivilegedObjects"),
        new Bean("logServerErrorDetail", boolean.class, true,
            "getLogServerErrorDetail", "setLogServerErrorDetail"),
        new Bean("options", String.class, null, "getOptions", "setOptions"),
        new Bean("queryTimeout", int.class, 0, "getQueryTimeout", "setQueryTimeout"),
        new Bean("quoteReturningIdentifiers", boolean.class, true,
            "getQuoteReturningIdentifiers", "setQuoteReturningIdentifiers"),
        new Bean("readOnly", boolean.class, false, "getReadOnly", "isReadOnly", "setReadOnly"),
        new Bean("readOnlyMode", String.class, "transaction", "getReadOnlyMode", "setReadOnlyMode"),
        new Bean("stringtype", String.class, null, "getStringType", "setStringType"),
        new Bean("xmlFactoryFactory", String.class, "",
            "getXmlFactoryFactory", "setXmlFactoryFactory")
    );

    @Test
    void accessorNamesMatchTheList() throws ReflectiveOperationException {
        Class<?> tier = Class.forName("org.stuntgres.ds.common.DsHonoured");
        List<String> expected = BEANS.stream().flatMap(b -> Arrays.stream(b.methods()))
            .sorted().toList();
        List<String> actual = Arrays.stream(tier.getDeclaredMethods())
            .filter(m -> Modifier.isPublic(m.getModifiers())).map(Method::getName).sorted().toList();
        assertEquals(expected, actual);
        for (Bean bean : BEANS) {
            for (String name : bean.methods()) {
                boolean setter = name.startsWith("set");
                Method method = setter ? tier.getDeclaredMethod(name, bean.type())
                    : tier.getDeclaredMethod(name);
                assertEquals(setter ? void.class : bean.type(), method.getReturnType(), name);
                assertFalse(Modifier.isStatic(method.getModifiers()), name);
            }
        }
    }

    @Test
    void defaultsComeFromPGProperty() throws ReflectiveOperationException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        for (Bean bean : BEANS) {
            assertReads(source, bean, bean.defaultValue());
        }
    }

    @Test
    void everyAccessorRoundTrips() throws ReflectiveOperationException, SQLException {
        for (Bean bean : BEANS) {
            Class<?> type = bean.type();
            Object value = type == boolean.class ? Boolean.TRUE : type == int.class ? 7
                : type == AutoSave.class ? AutoSave.ALWAYS : "v";
            String raw = type == boolean.class ? "true" : type == int.class ? "7"
                : type == AutoSave.class ? "always" : "v";
            PGSimpleDataSource generic = new PGSimpleDataSource();
            generic.setProperty(bean.property(), raw);
            assertReads(generic, bean, value);
            for (String name : bean.methods()) {
                if (name.startsWith("set")) {
                    PGSimpleDataSource source = new PGSimpleDataSource();
                    if (type == boolean.class) {
                        source.setProperty(bean.property(), "false");
                    }
                    accessor(name, type).invoke(source, value);
                    assertEquals(raw, source.getProperty(bean.property()), name);
                    assertReads(source, bean, value);
                    if (type == String.class) {
                        accessor(name, type).invoke(source, (Object) null);
                        assertReads(source, bean, bean.defaultValue());
                    }
                }
            }
        }
    }

    @Test
    void rawBooleanValuesAreNotTrimmedOrCoerced()
        throws ReflectiveOperationException, SQLException {
        // pgjdbc 42.7.13 boolean bean getters accept "TrUe", but not "true " or "1".
        for (Bean bean : BEANS) {
            if (bean.type() != boolean.class) {
                continue;
            }
            PGSimpleDataSource source = new PGSimpleDataSource();
            source.setProperty(bean.property(), "TrUe");
            assertReads(source, bean, true);
            for (String raw : List.of("true ", "1")) {
                source.setProperty(bean.property(), raw);
                assertReads(source, bean, false);
                assertEquals(raw, source.getProperty(bean.property()));
            }
        }
    }

    @Test
    void rawIntegerValuesUseStrictDecimalParsing()
        throws ReflectiveOperationException, SQLException {
        // pgjdbc 42.7.13 getDefaultRowFetchSize/getQueryTimeout parse signed ints without trimming.
        assertIntegerReads("defaultRowFetchSize", "getDefaultRowFetchSize");
        assertIntegerReads("queryTimeout", "getQueryTimeout");
    }

    @Test
    void autosaveReadsCaseInsensitivelyAndRejectsInvalidValues()
        throws ReflectiveOperationException, SQLException {
        // pgjdbc 42.7.13 getAutosave accepts mixed case; it rejects empty or unknown raw text.
        PGSimpleDataSource source = new PGSimpleDataSource();
        Method getter = accessor("getAutosave");
        source.setProperty("autosave", "AlWaYs");
        assertEquals(AutoSave.ALWAYS, getter.invoke(source));
        for (String raw : List.of("bogus", "")) {
            source.setProperty("autosave", raw);
            assertBeanFailure(IllegalArgumentException.class, () -> getter.invoke(source));
            assertEquals(raw, source.getProperty("autosave"));
        }
        // Stuntgres removes generic null values. pgjdbc's typed setAutosave(null) throws NPE.
        source.setProperty("autosave", null);
        assertEquals(AutoSave.NEVER, getter.invoke(source));
        Method setter = accessor("setAutosave", AutoSave.class);
        setter.invoke(source, AutoSave.CONSERVATIVE);
        assertBeanFailure(NullPointerException.class, () -> setter.invoke(source, (Object) null));
        assertEquals("conservative", source.getProperty("autosave"));
    }

    @Test
    void serializationPreservesRawPropertiesAndBeanValues()
        throws ReflectiveOperationException, SQLException, IOException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        accessor("setApplicationName", String.class).invoke(source, "v");
        source.setProperty("queryTimeout", "+7");
        source.setProperty("autosave", "AlWaYs");
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(source);
        }
        try (ObjectInputStream in = new ObjectInputStream(
            new ByteArrayInputStream(bytes.toByteArray()))) {
            PGSimpleDataSource copy = (PGSimpleDataSource) in.readObject();
            assertEquals("v", accessor("getApplicationName").invoke(copy));
            assertEquals("+7", copy.getProperty("queryTimeout"));
            assertEquals(7, accessor("getQueryTimeout").invoke(copy));
            assertEquals("AlWaYs", copy.getProperty("autosave"));
            assertEquals(AutoSave.ALWAYS, accessor("getAutosave").invoke(copy));
        }
    }

    @Test
    void urlReplacementUpdatesBeanValuesAndClearsOmittedProperties()
        throws ReflectiveOperationException, SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        accessor("setApplicationName", String.class).invoke(source, "v");
        accessor("setQueryTimeout", int.class).invoke(source, 7);
        PGSimpleDataSource donor = new PGSimpleDataSource();
        donor.setProperty("readOnly", "TrUe");
        donor.setProperty("queryTimeout", "+9");
        source.setUrl(donor.getUrl());
        assertEquals("stuntgres JDBC Driver", accessor("getApplicationName").invoke(source));
        assertEquals("TrUe", source.getProperty("readOnly"));
        assertEquals(Boolean.TRUE, accessor("isReadOnly").invoke(source));
        assertEquals("+9", source.getProperty("queryTimeout"));
        assertEquals(9, accessor("getQueryTimeout").invoke(source));
    }

    private static Method accessor(String name, Class<?>... parameters)
        throws NoSuchMethodException {
        return PGSimpleDataSource.class.getMethod(name, parameters);
    }

    private static void assertReads(PGSimpleDataSource source, Bean bean, Object expected)
        throws ReflectiveOperationException {
        for (String name : bean.methods()) {
            if (!name.startsWith("set")) {
                assertEquals(expected, accessor(name).invoke(source), name);
            }
        }
    }

    private static void assertIntegerReads(String property, String getterName)
        throws ReflectiveOperationException, SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        Method getter = accessor(getterName);
        source.setProperty(property, "+7");
        assertEquals(7, getter.invoke(source));
        source.setProperty(property, "-1");
        assertEquals(-1, getter.invoke(source));
        for (String raw : List.of(" 7", "", "2147483648")) {
            source.setProperty(property, raw);
            assertBeanFailure(NumberFormatException.class, () -> getter.invoke(source));
            assertEquals(raw, source.getProperty(property), property);
        }
        // Stuntgres removes generic null values rather than keeping the prior raw value.
        source.setProperty(property, null);
        assertEquals(0, getter.invoke(source));
    }

    private static void assertBeanFailure(Class<? extends RuntimeException> type, Executable call) {
        Throwable cause = assertThrowsExactly(InvocationTargetException.class, call).getCause();
        assertEquals(type, cause.getClass());
        assertNull(cause.getCause());
    }
}

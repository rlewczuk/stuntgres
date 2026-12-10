package org.stuntgres.ds.common;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGProperty;
import org.stuntgres.ds.PGSimpleDataSource;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DsStoreTypedReadTest {
    @Test
    void booleanReadsRespectRawValuesAndDefaults() throws SQLException {
        BaseDataSource source = new PGSimpleDataSource();
        String initialUrl = source.getUrl();
        assertEquals("true", source.getProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertTrue(source.getBooleanProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertEquals("false", source.getProperty(PGProperty.READ_ONLY));
        assertFalse(source.getBooleanProperty(PGProperty.READ_ONLY));

        source.setProperty("readOnly", "TrUe");
        assertTrue(source.getBooleanProperty(PGProperty.READ_ONLY));
        assertEquals("TrUe", source.getProperty(PGProperty.READ_ONLY));

        source.setProperty(PGProperty.LOG_SERVER_ERROR_DETAIL, "1");
        assertFalse(source.getBooleanProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertEquals("1", source.getProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        source.setProperty("logServerErrorDetail", "true ");
        assertFalse(source.getBooleanProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertEquals("true ", source.getProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));

        source.setProperty("readOnly", null);
        source.setProperty(PGProperty.LOG_SERVER_ERROR_DETAIL, null);
        assertFalse(source.getBooleanProperty(PGProperty.READ_ONLY));
        assertEquals("false", source.getProperty(PGProperty.READ_ONLY));
        assertTrue(source.getBooleanProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertEquals("true", source.getProperty(PGProperty.LOG_SERVER_ERROR_DETAIL));
        assertEquals(initialUrl, source.getUrl());
    }

    @Test
    void intReadsRespectSignedValuesAndDefaults() throws SQLException {
        BaseDataSource source = new PGSimpleDataSource();
        assertEquals("0", source.getProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals(0, source.getIntProperty(PGProperty.QUERY_TIMEOUT));

        source.setProperty("queryTimeout", "+7");
        assertEquals(7, source.getIntProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("+7", source.getProperty(PGProperty.QUERY_TIMEOUT));
        source.setProperty(PGProperty.QUERY_TIMEOUT, "-1");
        assertEquals(-1, source.getIntProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("-1", source.getProperty(PGProperty.QUERY_TIMEOUT));
    }

    @Test
    void intReadRejectsMalformedValuesWithoutChangingThem() throws SQLException {
        BaseDataSource source = new PGSimpleDataSource();
        String initialUrl = source.getUrl();
        for (String raw : new String[] {" 7", "", "2147483648"}) {
            source.setProperty(PGProperty.QUERY_TIMEOUT, raw);
            assertEquals(raw, source.getProperty(PGProperty.QUERY_TIMEOUT));
            NumberFormatException failure = assertThrowsExactly(NumberFormatException.class,
                () -> source.getIntProperty(PGProperty.QUERY_TIMEOUT), "queryTimeout: [" + raw + "]");
            assertNull(failure.getCause());
            assertEquals(raw, source.getProperty(PGProperty.QUERY_TIMEOUT));
        }

        source.setProperty("queryTimeout", null);
        assertEquals(0, source.getIntProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("0", source.getProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals(initialUrl, source.getUrl());
    }

    @Test
    void typedReadsFollowUrlReplacement() {
        BaseDataSource source = new PGSimpleDataSource();
        source.setProperty(PGProperty.READ_ONLY, "false");
        source.setProperty(PGProperty.QUERY_TIMEOUT, "-1");

        source.setUrl("jdbc:stuntgres://a/first?readOnly=TrUe&queryTimeout=%2B7");
        assertTrue(source.getBooleanProperty(PGProperty.READ_ONLY));
        assertEquals("TrUe", source.getProperty(PGProperty.READ_ONLY));
        assertEquals(7, source.getIntProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("+7", source.getProperty(PGProperty.QUERY_TIMEOUT));

        source.setUrl("jdbc:stuntgres://b/second");
        assertFalse(source.getBooleanProperty(PGProperty.READ_ONLY));
        assertEquals("false", source.getProperty(PGProperty.READ_ONLY));
        assertEquals(0, source.getIntProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("0", source.getProperty(PGProperty.QUERY_TIMEOUT));
        assertEquals("jdbc:stuntgres://b:5432/second", source.getUrl());
    }
}

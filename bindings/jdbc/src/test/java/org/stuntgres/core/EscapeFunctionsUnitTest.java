package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

// Literals: JDBC-TYPES §4.3 and sql-functions.tsv, recorded via pgjdbc Connection.nativeSQL.
@UnitTest
class EscapeFunctionsUnitTest {
    private static final List<String> ARGS = List.of("a1", " a2", " a3", " a4", " a5");

    @Test
    void aliases() throws SQLException {
        row("ceiling", 1, "ceil(a1)");
        row("log", 1, "ln(a1)"); row("log10", 1, "log(a1)");
        row("power", 2, "pow(a1, a2)"); row("truncate", 2, "trunc(a1, a2)");
        row("char", 1, "chr(a1)");
        row("insert", 4, "overlay(a1 placing  a4 from  a2 for  a3)");
        row("left", 2, "substring(a1 for  a2)");
        row("length", 1, "length(trim(trailing from a1))");
        row("locate", 2, "position(a1 in  a2)");
        row("ltrim", 1, "trim(leading from a1)");
        row("right", 2, "substring(a1 from (length(a1)+1- a2))");
        row("rtrim", 1, "trim(trailing from a1)");
        row("space", 1, "repeat(' ',a1)");
        row("substring", 2, "substr(a1, a2)");
        row("substring", 3, "substr(a1, a2, a3)");
        row("ucase", 1, "upper(a1)");
        row("curdate", 0, "current_date"); row("curtime", 0, "current_time");
        row("dayname", 1, "to_char(a1,'Day')");
        row("dayofmonth", 1, "extract(day from a1)");
        row("dayofweek", 1, "extract(dow from a1)+1");
        row("dayofyear", 1, "extract(doy from a1)");
        row("hour", 1, "extract(hour from a1)");
        row("minute", 1, "extract(minute from a1)");
        row("month", 1, "extract(month from a1)");
        row("monthname", 1, "to_char(a1,'Month')");
        row("quarter", 1, "extract(quarter from a1)");
        row("second", 1, "extract(second from a1)");
        row("week", 1, "extract(week from a1)");
        row("year", 1, "extract(year from a1)");
        row("database", 0, "current_database()");
        row("ifnull", 2, "coalesce(a1, a2)");
        row("user", 0, "user");
        String[] expected = {"()", "(a1)", "(a1|| a2)", "(a1|| a2|| a3)",
            "(a1|| a2|| a3|| a4)", "(a1|| a2|| a3|| a4|| a5)"};
        for (int count = 0; count <= 5; count++) row("concat", count, expected[count]);
    }

    @Test
    void timestampUnitsAndRawArguments() throws SQLException {
        String[][] additions = {
            {"SQL_TSI_DAY", "(CAST( n||' day' as interval)+ ts)"},
            {"SQL_TSI_SECOND", "(CAST( n||' second' as interval)+ ts)"},
            {"SQL_TSI_HOUR", "(CAST( n||' hour' as interval)+ ts)"},
            {"SQL_TSI_MINUTE", "(CAST( n||' minute' as interval)+ ts)"},
            {"SQL_TSI_MONTH", "(CAST( n||' month' as interval)+ ts)"},
            {"SQL_TSI_WEEK", "(CAST( n||' week' as interval)+ ts)"},
            {"SQL_TSI_YEAR", "(CAST( n||' year' as interval)+ ts)"},
            {"sql_tsi_day", "(CAST( n||' day' as interval)+ ts)"},
            {"Sql_Tsi_Hour", "(CAST( n||' hour' as interval)+ ts)"},
            {"SQL_TSI_dAy", "(CAST( n||' day' as interval)+ ts)"}};
        for (String[] row : additions) translated("timestampadd", row[1], row[0], " n", " ts");
        String[][] differences = {
            {"SQL_TSI_DAY", "extract( day from ( t2- t1))"},
            {"SQL_TSI_HOUR", "extract( hour from ( t2- t1))"},
            {"SQL_TSI_MINUTE", "extract( minute from ( t2- t1))"},
            {"sql_tsi_day", "extract( day from ( t2- t1))"},
            {"Sql_Tsi_Hour", "extract( hour from ( t2- t1))"},
            {"SQL_TSI_dAy", "extract( day from ( t2- t1))"}};
        for (String[] row : differences) translated("timestampdiff", row[1], row[0], " t1", " t2");
        translated("TimeStampAdd", "(CAST( 1+2||' day' as interval)+ ts)",
                new StringBuilder("SQL_TSI_DAY"), new StringBuilder(" 1+2"),
                new StringBuilder(" ts"));
        translated("TimeStampDiff", "extract( second from ( t2- t1))",
                new StringBuilder("SQL_TSI_SECOND"),
                new StringBuilder(" t1"), new StringBuilder(" t2"));
    }

    @Test
    void rejectedArities() {
        rejected("curdate curtime database user", "0", "no arguments");
        rejected("ceiling log log10 char lcase length ltrim rtrim space ucase dayname "
                + "dayofmonth dayofweek dayofyear hour minute month monthname quarter second "
                + "week year", "1", "exactly one argument");
        rejected("power truncate left right ifnull", "2", "exactly two arguments");
        rejected("timestampadd timestampdiff", "3", "exactly three arguments");
        rejected("insert", "4", "exactly four arguments");
        rejected("locate substring", "23", "two or three arguments");
        error("LcAsE", List.of(), "42601", "The function escape lcase takes exactly one argument.");
        for (String name : List.of("timestampadd", "timestampdiff"))
            error(name, List.of("DAY", " n"), "42601",
                    "The function escape " + name + " takes exactly three arguments.");
    }

    @Test
    void rejectedUnits() {
        for (String name : List.of("timestampadd", "timestampdiff")) {
            for (String unit : List.of("DAY", "SQL_TSIXDAY", "xxx_xxx_DAY", "'SQL_TSI_DAY'",
                    " SQL_TSI_DAY ")) unitError(name, unit, "42601");
            unitError(name, "SQL_TSI_FRAC_SECOND", "0A000");
            unitError(name, "sql_tsi_FrAc_SeCoNd", "0A000");
            for (String unit : List.of("SQL_TSI_DAYS", "SQL_TSI_", "SQL_TSI_MILLISECOND"))
                unitError(name, unit, name.equals("timestampadd") ? "0A000" : "42601");
        }
        for (String unit : List.of("SQL_TSI_WEEK", "SQL_TSI_MONTH", "SQL_TSI_QUARTER",
                "SQL_TSI_YEAR")) unitError("timestampdiff", unit, "42601");
    }

    @Test
    void unrecognizedNames() throws SQLException {
        String names = "abs acos asin atan atan2 cos cot degrees exp floor mod pi radians rand "
                + "round sign sin sqrt tan ascii repeat replace now convert char_length "
                + "character_length octet_length position extract current_date current_time "
                + "current_timestamp bit_length difference soundex nosuchfunction";
        for (String name : names.split(" ")) for (int count = 0; count <= 5; count++) {
            StringBuilder out = new StringBuilder();
            assertFalse(EscapeFunctions.append(out, name, ARGS.subList(0, count)), name);
            assertEquals("", out.toString(), name);
        }
        StringBuilder out = new StringBuilder("prefix");
        assertFalse(EscapeFunctions.append(out, "NoSuchFunction", ARGS));
        assertEquals("prefix", out.toString());
    }

    @Test
    void featureSmoke() throws SQLException {
        row("lcase", 1, "lower(a1)");
        row("LEFT", 2, "substring(a1 for  a2)");
        row("concat", 0, "()");
        row("locate", 3, "( a3*sign(position(a1 in substring( a2 from  a3)))"
                + "+position(a1 in substring( a2 from  a3)))");
        translated("timestampadd", "(CAST(( n::int * 3) || ' month' as interval)+ ts)",
                "SQL_TSI_QUARTER", " n", " ts");
        translated("timestampdiff", "extract( second from ( t2- t1))",
                "SQL_TSI_SECOND", " t1", " t2");
        StringBuilder out = new StringBuilder();
        assertFalse(EscapeFunctions.append(out, "abs", List.of("a1")));
        assertEquals("", out.toString());
        unitError("timestampadd", "SQL_TSI_FRAC_SECOND", "0A000");
        unitError("timestampadd", "DAY", "42601");
        unitError("timestampadd", "SQL_TSI_DAYS", "0A000");
        unitError("timestampdiff", "SQL_TSI_WEEK", "42601");
    }

    private static void row(String name, int count, String expected) throws SQLException {
        translated(name, expected, ARGS.subList(0, count).toArray(CharSequence[]::new));
    }
    private static void translated(String name, String expected, CharSequence... args)
            throws SQLException {
        StringBuilder out = new StringBuilder();
        assertTrue(EscapeFunctions.append(out, name, List.of(args)), name);
        assertEquals(expected, out.toString(), name);
    }
    private static void rejected(String names, String accepted, String description) {
        List<String> args = List.of("SQL_TSI_DAY", " a2", " a3", " a4", " a5");
        for (String name : names.split(" ")) for (int count = 0; count <= 5; count++)
            if (!accepted.contains(Integer.toString(count)))
                error(name, args.subList(0, count), "42601",
                        "The function escape " + name + " takes " + description + ".");
    }
    private static void unitError(String name, String unit, String state) {
        error(name, List.of(unit, " n", " ts"), state, "The interval unit " + unit
                + " is not supported by the function escape " + name + ".");
    }
    private static void error(String name, List<String> args, String state, String message) {
        PSQLException error = assertThrows(PSQLException.class,
                () -> EscapeFunctions.append(new StringBuilder(), name, args), name);
        assertEquals(PSQLException.class, error.getClass(), name);
        assertEquals(state, error.getSQLState(), name);
        assertEquals(message, error.getMessage(), name);
    }
}

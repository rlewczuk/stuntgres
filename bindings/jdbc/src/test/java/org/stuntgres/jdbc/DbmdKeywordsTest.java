package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** The SQL keyword answer and the JDBC escape function lists of the metadata chain. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdKeywordsTest {
    private static final String SQL_KEYWORDS =
            "abort,absent,access,aggregate,also,analyse,analyze,attach,backward,bit,cache," +
            "checkpoint,class,cluster,columns,comment,comments,compression,concurrently," +
            "conditional,configuration,conflict,connection,content,conversion,copy,cost,csv," +
            "current_catalog,current_schema,database,delimiter,delimiters,depends,detach," +
            "dictionary,disable,discard,do,document,empty,enable,encoding,encrypted,enforced," +
            "enum,error,event,exclusive,explain,expression,extension,family,finalize,force," +
            "format,forward,freeze,functions,generated,greatest,groups,handler,header,if," +
            "ilike,immutable,implicit,import,include,indent,index,indexes,inherit,inherits," +
            "inline,instead,isnull,json,json_array,json_arrayagg,json_exists,json_object," +
            "json_objectagg,json_query,json_scalar,json_serialize,json_table,json_value,keep," +
            "keys,label,leakproof,least,limit,listen,load,location,lock,locked,logged," +
            "mapping,materialized,merge_action,mode,move,nested,nfc,nfd,nfkc,nfkd,nothing," +
            "notify,notnull,nowait,objects,off,offset,oids,omit,operator,owned,owner," +
            "parallel,parser,passing,password,period,plan,plans,policy,prepared,procedural," +
            "procedures,program,publication,quote,quotes,reassign,refresh,reindex,rename," +
            "replace,replica,reset,restrict,returning,routines,rule,scalar,schemas,sequences," +
            "server,setof,share,show,skip,snapshot,stable,standalone,statistics,stdin,stdout," +
            "storage,stored,strict,string,strip,subscription,support,sysid,tables,tablespace," +
            "target,temp,template,text,truncate,trusted,types,unconditional,unencrypted," +
            "unlisten,unlogged,until,vacuum,valid,validate,validator,variadic,verbose," +
            "version,views,virtual,volatile,whitespace,wrapper,xml,xmlattributes,xmlconcat," +
            "xmlelement,xmlexists,xmlforest,xmlnamespaces,xmlparse,xmlpi,xmlroot," +
            "xmlserialize,xmltable,yes";

    private static final String NUMERIC_FUNCTIONS =
            "abs,acos,asin,atan,atan2,ceiling,cos,cot,degrees,exp,floor,log,log10,mod,pi,"
                    + "power,radians,round,sign,sin,sqrt,tan,truncate";

    private static final String STRING_FUNCTIONS =
            "ascii,char,concat,lcase,left,length,ltrim,repeat,rtrim,space,substring,ucase,"
                    + "replace";

    private static final String SYSTEM_FUNCTIONS = "database,ifnull,user";

    private static final String TIME_DATE_FUNCTIONS =
            "curdate,curtime,dayname,dayofmonth,dayofweek,dayofyear,hour,minute,month,"
                    + "monthname,now,quarter,second,week,year,timestampadd";

    @Test
    void keywords(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            String keywords = connection.getMetaData().getSQLKeywords();
            String[] words = keywords.split(",");
            List<String> present = List.of(words);
            assertAll(
                    () -> assertEquals(SQL_KEYWORDS, keywords, "getSQLKeywords"),
                    () -> assertEquals(1710, keywords.length(), "keyword characters"),
                    () -> assertFalse(present.contains("select"), "contains select"),
                    () -> assertFalse(present.contains("from"), "contains from"),
                    () -> assertFalse(present.contains("where"), "contains where"),
                    () -> assertFalse(present.contains("table"), "contains table"));
            for (int i = 0; i < words.length; i++) {
                String word = words[i];
                assertEquals(word.toLowerCase(Locale.ROOT), word, "lower case: " + word);
                if (i > 0) {
                    assertTrue(words[i - 1].compareTo(word) < 0,
                            "ascending: " + words[i - 1] + " then " + word);
                }
            }
        }
    }

    @Test
    void keywordsCached(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        try (Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals(SQL_KEYWORDS, metadata.getSQLKeywords(), "first getSQLKeywords");
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertEquals(SQL_KEYWORDS, metadata.getSQLKeywords(),
                    "getSQLKeywords in a failed transaction");
            assertSqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            connection.close();
            assertSqlState("08003", metadata::getSQLKeywords);
            assertEquals(NUMERIC_FUNCTIONS, metadata.getNumericFunctions(),
                    "getNumericFunctions on a closed connection");
        } finally {
            connection.close();
        }
    }

    @Test
    void functionLists(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> assertEquals(NUMERIC_FUNCTIONS, metadata.getNumericFunctions(),
                            "getNumericFunctions"),
                    () -> assertEquals(STRING_FUNCTIONS, metadata.getStringFunctions(),
                            "getStringFunctions"),
                    () -> assertEquals(SYSTEM_FUNCTIONS, metadata.getSystemFunctions(),
                            "getSystemFunctions"),
                    () -> assertEquals(TIME_DATE_FUNCTIONS, metadata.getTimeDateFunctions(),
                            "getTimeDateFunctions"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void functionsAreEscapes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            List<Executable> checks = new ArrayList<>();
            for (String list : List.of(NUMERIC_FUNCTIONS, STRING_FUNCTIONS, SYSTEM_FUNCTIONS,
                    TIME_DATE_FUNCTIONS)) {
                for (String name : list.split(",")) {
                    String sql = "SELECT {fn " + escapeCall(name) + "}";
                    checks.add(() -> {
                        String nativeSql = connection.nativeSQL(sql);
                        assertAll(
                                () -> assertFalse(nativeSql.isEmpty(), "empty rewrite: " + sql),
                                () -> assertFalse(nativeSql.contains("{fn"),
                                        "not rewritten: " + sql + " -> " + nativeSql));
                    });
                }
            }
            assertAll(checks);
        }
    }

    /** A call with plausible arguments and the arity the escape processor requires. */
    private static String escapeCall(String name) {
        return switch (name) {
            case "abs" -> "abs(-1)";
            case "acos" -> "acos(0)";
            case "asin" -> "asin(0)";
            case "atan" -> "atan(1)";
            case "atan2" -> "atan2(1, 2)";
            case "ceiling" -> "ceiling(1.5)";
            case "cos" -> "cos(0)";
            case "cot" -> "cot(1)";
            case "degrees" -> "degrees(3.141592653589793)";
            case "exp" -> "exp(1)";
            case "floor" -> "floor(1.5)";
            case "log" -> "log(10)";
            case "log10" -> "log10(100)";
            case "mod" -> "mod(5, 2)";
            case "pi" -> "pi()";
            case "power" -> "power(2, 3)";
            case "radians" -> "radians(180)";
            case "round" -> "round(1.5)";
            case "sign" -> "sign(-1)";
            case "sin" -> "sin(0)";
            case "sqrt" -> "sqrt(4)";
            case "tan" -> "tan(0)";
            case "truncate" -> "truncate(1.5, 1)";
            case "ascii" -> "ascii('a')";
            case "char" -> "char(65)";
            case "concat" -> "concat('a', 'b')";
            case "lcase" -> "lcase('A')";
            case "left" -> "left('abc', 1)";
            case "length" -> "length('abc')";
            case "ltrim" -> "ltrim(' a')";
            case "repeat" -> "repeat('ab', 2)";
            case "rtrim" -> "rtrim('a ')";
            case "space" -> "space(3)";
            case "substring" -> "substring('abc', 1, 1)";
            case "ucase" -> "ucase('a')";
            case "replace" -> "replace('abc', 'b', 'd')";
            case "database" -> "database()";
            case "ifnull" -> "ifnull(NULL, 1)";
            case "user" -> "user()";
            case "curdate" -> "curdate()";
            case "curtime" -> "curtime()";
            case "dayname" -> "dayname({d '2024-01-01'})";
            case "dayofmonth" -> "dayofmonth({d '2024-01-01'})";
            case "dayofweek" -> "dayofweek({d '2024-01-01'})";
            case "dayofyear" -> "dayofyear({d '2024-01-01'})";
            case "hour" -> "hour({t '12:00:00'})";
            case "minute" -> "minute({t '12:00:00'})";
            case "month" -> "month({d '2024-01-01'})";
            case "monthname" -> "monthname({d '2024-01-01'})";
            case "now" -> "now()";
            case "quarter" -> "quarter({d '2024-01-01'})";
            case "second" -> "second({t '12:00:00'})";
            case "week" -> "week({d '2024-01-01'})";
            case "year" -> "year({d '2024-01-01'})";
            case "timestampadd" -> "timestampadd(SQL_TSI_DAY, 1, {d '2024-01-01'})";
            default -> throw new AssertionError("No plausible call for escape function " + name);
        };
    }
}
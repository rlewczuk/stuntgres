package org.stuntgres;

import java.sql.DriverPropertyInfo;
import java.util.HashMap;
import java.util.Map;
import java.util.Properties;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Connection property metadata and accessors for local or inherited string values. */
public enum PGProperty {
    // Constant metadata is the data table specified by JDBC-CORE section 3.3.
    ADAPTIVE_FETCH("adaptiveFetch", "false",
            "Records whether adaptive fetch sizing is requested."),
    ADAPTIVE_FETCH_MAXIMUM("adaptiveFetchMaximum", "-1",
            "Records the upper bound requested for adaptive fetch sizing."),
    ADAPTIVE_FETCH_MINIMUM("adaptiveFetchMinimum", "0",
            "Records the lower bound requested for adaptive fetch sizing."),
    ALLOW_ENCODING_CHANGES("allowEncodingChanges", "false",
            "Allows the session encoding check to accept encodings other than UTF8."),
    APPLICATION_NAME("ApplicationName", "stuntgres JDBC Driver",
            "Names the application in session information."),
    ASSUME_MIN_SERVER_VERSION("assumeMinServerVersion", null,
            "Records the minimum server version assumed by the application."),
    AUTHENTICATION_PLUGIN_CLASS_NAME("authenticationPluginClassName", null,
            "Records the requested authentication plugin class name."),
    AUTOSAVE("autosave", "never",
            "Selects the automatic savepoint policy.", "always", "never", "conservative"),
    BINARY_TRANSFER("binaryTransfer", "true",
            "Records whether binary value transfer is requested."),
    BINARY_TRANSFER_DISABLE("binaryTransferDisable", "",
            "Lists types for which binary transfer is not requested."),
    BINARY_TRANSFER_ENABLE("binaryTransferEnable", "",
            "Lists types for which binary transfer is requested."),
    CANCEL_SIGNAL_TIMEOUT("cancelSignalTimeout", "10",
            "Records the requested cancellation signal timeout in seconds."),
    CHANNEL_BINDING("channelBinding", "prefer",
            "Records the requested channel binding policy.", "disable", "prefer", "require"),
    CLASS_LOADER_STRATEGY("classLoaderStrategy", "driver-first",
            "Records the requested class loader search policy.",
            "driver", "driver-first", "context-first"),
    CLEANUP_SAVEPOINTS("cleanupSavepoints", "false",
            "Selects whether automatic savepoints are released after use.", "true", "false"),
    CONNECT_EXECUTOR("connectExecutor", null,
            "Records the executor class requested for connection establishment."),
    CONNECT_EXECUTOR_ARG("connectExecutorArg", null,
            "Records an argument for the requested connection executor."),
    CONNECT_TIMEOUT("connectTimeout", "10",
            "Records the requested connection timeout in seconds."),
    CONVERT_BOOLEAN_TO_NUMERIC("convertBooleanToNumeric", "false",
            "Enables boolean conversion to numeric values."),
    CURRENT_SCHEMA("currentSchema", null,
            "Specifies the session schema search path."),
    DATABASE_METADATA_CACHE_FIELDS("databaseMetadataCacheFields", "65536",
            "Records the requested field count limit for metadata caching."),
    DATABASE_METADATA_CACHE_FIELDS_MIB("databaseMetadataCacheFieldsMiB", "5",
            "Records the requested metadata cache size in mebibytes."),
    DEFAULT_ROW_FETCH_SIZE("defaultRowFetchSize", "0",
            "Sets the initial row fetch size hint for statements."),
    DISABLE_COLUMN_SANITISER("disableColumnSanitiser", "false",
            "Disables column label sanitising during column lookup."),
    ESCAPE_SYNTAX_CALL_MODE("escapeSyntaxCallMode", "select",
            "Selects the interpretation of JDBC call escapes.", "select", "callIfNoReturn", "call"),
    FLUSH_CACHE_ON_DDL("flushCacheOnDdl", "true",
            "Records whether DDL should invalidate cached statements."),
    GROUP_STARTUP_PARAMETERS("groupStartupParameters", "false",
            "Records whether startup parameters should be grouped."),
    GSS_ENC_MODE("gssEncMode", "allow",
            "Records the requested GSS encryption policy.", "disable", "allow", "prefer", "require"),
    GSS_LIB("gsslib", "auto",
            "Records the requested GSS implementation.", "auto", "sspi", "gssapi"),
    GSS_RESPONSE_TIMEOUT("gssResponseTimeout", "5000",
            "Records the requested GSS response timeout in milliseconds."),
    GSS_USE_DEFAULT_CREDS("gssUseDefaultCreds", "false",
            "Records whether default GSS credentials are requested."),
    HIDE_UNPRIVILEGED_OBJECTS("hideUnprivilegedObjects", "false",
            "Hides inaccessible objects from supported metadata listings."),
    HOST_RECHECK_SECONDS("hostRecheckSeconds", "10",
            "Records the requested interval between host status checks in seconds."),
    JAAS_APPLICATION_NAME("jaasApplicationName", "pgjdbc",
            "Records the JAAS application configuration name."),
    JAAS_LOGIN("jaasLogin", "true",
            "Records whether a JAAS login is requested."),
    KERBEROS_SERVER_NAME("kerberosServerName", null,
            "Records the Kerberos server principal name."),
    LOAD_BALANCE_HOSTS("loadBalanceHosts", "false",
            "Records whether connection attempts should balance across hosts."),
    LOCAL_SOCKET_ADDRESS("localSocketAddress", null,
            "Records the requested local socket address."),
    LOGGER_FILE("loggerFile", null,
            "Records the requested driver log file path."),
    LOGGER_LEVEL("loggerLevel", null,
            "Records the requested driver logging level.", "OFF", "DEBUG", "TRACE"),
    LOGIN_TIMEOUT("loginTimeout", "0",
            "Limits connection establishment time in seconds."),
    LOG_SERVER_ERROR_DETAIL("logServerErrorDetail", "true",
            "Includes server error detail in reported diagnostics."),
    LOG_UNCLOSED_CONNECTIONS("logUnclosedConnections", "false",
            "Records whether unclosed connections should be logged."),
    MAX_RESULT_BUFFER("maxResultBuffer", null,
            "Records the requested maximum result buffering size."),
    MAX_SEND_BUFFER_SIZE("maxSendBufferSize", "8192",
            "Records the requested maximum send buffer size."),
    OPTIONS("options", null,
            "Supplies additional session startup options."),
    PASSWORD("password", null,
            "Supplies the connection password."),
    PEM_KEY_ALGORITHM("pemKeyAlgorithm", "RSA",
            "Records the algorithm requested for PEM private keys."),
    PG_DBNAME("PGDBNAME", null,
            "Names the database requested by the client.", true),
    PG_HOST("PGHOST", "localhost",
            "Names the cluster host requested by the client."),
    PG_PORT("PGPORT", "5432",
            "Specifies the cluster port requested by the client."),
    PREFER_QUERY_MODE("preferQueryMode", "extended",
            "Records the requested query execution mode.",
            "extended", "extendedForPrepared", "extendedCacheEverything", "simple"),
    PREPARED_STATEMENT_CACHE_QUERIES("preparedStatementCacheQueries", "256",
            "Records the requested number of cached prepared statements."),
    PREPARED_STATEMENT_CACHE_SIZE_MIB("preparedStatementCacheSizeMiB", "5",
            "Records the requested prepared statement cache size in mebibytes."),
    PREPARE_THRESHOLD("prepareThreshold", "5",
            "Records the execution threshold requested for server preparation."),
    PROTOCOL_VERSION("protocolVersion", "3",
            "Records the requested protocol version.", "3"),
    QUERY_TIMEOUT("queryTimeout", "0",
            "Sets the initial statement query timeout in seconds."),
    QUOTE_RETURNING_IDENTIFIERS("quoteReturningIdentifiers", "true",
            "Enables quoting of column identifiers requested for generated keys."),
    READ_ONLY("readOnly", "false",
            "Sets the initial connection read only setting."),
    READ_ONLY_MODE("readOnlyMode", "transaction",
            "Selects how read only settings affect transactions.", "ignore", "transaction", "always"),
    RECEIVE_BUFFER_SIZE("receiveBufferSize", "-1",
            "Records the requested socket receive buffer size."),
    REPLICATION("replication", null,
            "Records the requested replication connection setting."),
    REQUIRE_AUTH("requireAuth", null,
            "Records the requested allowed or excluded authentication methods.",
            "password", "md5", "gss", "sspi", "scram-sha-256", "none",
            "!password", "!md5", "!gss", "!sspi", "!scram-sha-256", "!none"),
    REWRITE_BATCHED_INSERTS("reWriteBatchedInserts", "false",
            "Records whether rewriting batched inserts is requested."),
    REWRITE_BATCHED_INSERTS_SIZE("reWriteBatchedInsertsSize", "0",
            "Records the requested size of rewritten insert batches."),
    SCRAM_MAX_ITERATIONS("scramMaxIterations", "100000",
            "Records the requested upper limit for SCRAM iterations."),
    SEND_BUFFER_SIZE("sendBufferSize", "-1",
            "Records the requested socket send buffer size."),
    SERVICE("service", null,
            "Records a requested connection service name."),
    SOCKET_FACTORY("socketFactory", null,
            "Records the requested socket factory class name."),
    SOCKET_FACTORY_ARG("socketFactoryArg", null,
            "Records an argument for the requested socket factory."),
    SOCKET_TIMEOUT("socketTimeout", "0",
            "Records the requested socket timeout in seconds."),
    SSL("ssl", null,
            "Records whether SSL is requested."),
    SSL_CERT("sslcert", null,
            "Records the requested client SSL certificate path."),
    SSL_FACTORY("sslfactory", null,
            "Records the requested SSL factory class name."),
    SSL_FACTORY_ARG("sslfactoryarg", null,
            "Records an argument for the requested SSL factory."),
    SSL_HOSTNAME_VERIFIER("sslhostnameverifier", null,
            "Records the requested SSL hostname verifier class name."),
    SSL_KEY("sslkey", null,
            "Records the requested client SSL private key path."),
    SSL_MODE("sslmode", null,
            "Records the requested SSL policy.",
            "disable", "allow", "prefer", "require", "verify-ca", "verify-full"),
    SSL_NEGOTIATION("sslNegotiation", "postgres",
            "Records the requested SSL negotiation protocol.", "postgres", "direct"),
    SSL_PASSWORD("sslpassword", null,
            "Records the requested SSL private key password."),
    SSL_PASSWORD_CALLBACK("sslpasswordcallback", null,
            "Records the callback class requested for SSL key passwords."),
    SSL_RESPONSE_TIMEOUT("sslResponseTimeout", "5000",
            "Records the requested SSL response timeout in milliseconds."),
    SSL_ROOT_CERT("sslrootcert", null,
            "Records the requested trusted SSL certificate path."),
    SSPI_SERVICE_CLASS("sspiServiceClass", "POSTGRES",
            "Records the service class requested for SSPI authentication."),
    STRING_TYPE("stringtype", null,
            "Selects the parameter type used for string values.", "unspecified", "varchar"),
    TARGET_SERVER_TYPE("targetServerType", "any",
            "Records the requested server role selection policy.",
            "any", "primary", "master", "slave", "secondary",
            "preferSlave", "preferSecondary", "preferPrimary"),
    TCP_KEEP_ALIVE("tcpKeepAlive", "false",
            "Records whether TCP keepalive is requested."),
    TCP_NO_DELAY("tcpNoDelay", "true",
            "Records whether TCP delay suppression is requested."),
    UNKNOWN_LENGTH("unknownLength", "2147483647",
            "Records the reported length for types whose size is unknown."),
    USER("user", null,
            "Names the connection user requested by the client.", true),
    USE_SPNEGO("useSpnego", "false",
            "Records whether SPNEGO authentication is requested."),
    XML_FACTORY_FACTORY("xmlFactoryFactory", "",
            "Names the factory provider used by SQLXML processing.");

    private static final Map<String, PGProperty> BY_NAME = new HashMap<>(128);

    static {
        for (PGProperty property : values()) {
            BY_NAME.put(property.name, property);
        }
    }

    private final String name;
    private final String defaultValue;
    private final String description;
    private final boolean required;
    private final String[] choices;

    PGProperty(String name, String defaultValue, String description) {
        this(name, defaultValue, description, false, null);
    }

    PGProperty(String name, String defaultValue, String description, boolean required) {
        this(name, defaultValue, description, required, null);
    }

    PGProperty(String name, String defaultValue, String description, String... choices) {
        this(name, defaultValue, description, false, choices);
    }

    PGProperty(String name, String defaultValue, String description, boolean required,
            String[] choices) {
        this.name = name;
        this.defaultValue = defaultValue;
        this.description = description;
        this.required = required;
        this.choices = choices;
    }

    /** Returns the case-sensitive property name. */
    public String getName() {
        return name;
    }

    /** Returns the enum default, or null if no default is specified. */
    public String getDefaultValue() {
        return defaultValue;
    }

    /** Returns whether this property is required in connection metadata. */
    public boolean isRequired() {
        return required;
    }

    /** Returns the driver's description of this property. */
    public String getDescription() {
        return description;
    }

    /** Returns the shared ordered choice array, or null when choices are unspecified. */
    public String[] getChoices() {
        return choices;
    }

    /** Reads a local or inherited string, falling back to the enum default. */
    public String getOrDefault(Properties properties) {
        return properties.getProperty(name, defaultValue);
    }

    /** Reads a local or inherited string without applying the enum default. */
    public String getOrNull(Properties properties) {
        return properties.getProperty(name);
    }

    /** Stores a string without validation, or removes the local entry when value is null. */
    public void set(Properties properties, String value) {
        if (value == null) {
            properties.remove(name);
        } else {
            properties.setProperty(name, value);
        }
    }

    /** Stores the canonical string representation of a boolean. */
    public void set(Properties properties, boolean value) {
        set(properties, Boolean.toString(value));
    }

    /** Stores the canonical string representation of an integer. */
    public void set(Properties properties, int value) {
        set(properties, Integer.toString(value));
    }

    /** Parses the effective string with Boolean.parseBoolean. */
    public boolean getBoolean(Properties properties) {
        return Boolean.parseBoolean(getOrDefault(properties));
    }

    /**
     * Parses the effective string as an integer.
     *
     * @throws PSQLException with SQLState 22023 if the effective value is not an integer
     */
    public int getInt(Properties properties) throws PSQLException {
        return parseInteger(getOrDefault(properties));
    }

    /**
     * Parses the effective string as an integer, returning zero if no effective value exists.
     *
     * @throws NumberFormatException if a non-null effective value is not an integer
     */
    public int getIntNoCheck(Properties properties) {
        String value = getOrDefault(properties);
        return value == null ? 0 : Integer.parseInt(value);
    }

    /**
     * Parses the effective string as an integer, returning null if no effective value exists.
     *
     * @throws PSQLException with SQLState 22023 if a non-null value is not an integer
     */
    public Integer getInteger(Properties properties) throws PSQLException {
        String value = getOrDefault(properties);
        return value == null ? null : parseInteger(value);
    }

    /**
     * Returns the local string stored for this property, excluding inherited defaults and
     * non-String values.
     *
     * @param properties the property set
     * @return the local string, or null
     */
    public String getSetString(Properties properties) {
        Object value = properties.get(name);
        return value instanceof String ? (String) value : null;
    }

    /** Returns whether the local entry is a string, excluding inherited defaults. */
    public boolean isPresent(Properties properties) {
        return getSetString(properties) != null;
    }

    /** Returns fresh metadata with the effective value and the shared choice array. */
    public DriverPropertyInfo toDriverPropertyInfo(Properties properties) {
        DriverPropertyInfo info = new DriverPropertyInfo(name, getOrDefault(properties));
        info.required = required;
        info.description = description;
        info.choices = choices;
        return info;
    }

    /** Returns the property with this exact name, or null for null or an unknown name. */
    public static PGProperty forName(String name) {
        return name == null ? null : BY_NAME.get(name);
    }

    private int parseInteger(String value) throws PSQLException {
        try {
            return Integer.parseInt(value);
        } catch (NumberFormatException cause) {
            throw new PSQLException("Invalid value for " + name + ": " + value + ".",
                    PSQLState.INVALID_PARAMETER_VALUE, cause);
        }
    }
}

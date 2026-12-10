package org.stuntgres.ds.common;

import java.io.PrintWriter;
import java.io.Serializable;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Properties;
import java.util.logging.Logger;
import javax.sql.CommonDataSource;
import org.stuntgres.PGProperty;
import org.stuntgres.core.DriverUrl;
import org.stuntgres.jdbc.AutoSave;
import org.stuntgres.jdbc.PreferQueryMode;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Base class for Stuntgres data sources and their connection properties. */
public abstract class BaseDataSource implements CommonDataSource, Serializable {
    private static final long serialVersionUID = 1L;

    private String[] serverNames = {DsUrlSupport.DEFAULT_SERVER};
    private int[] portNumbers = {0};
    private String databaseName = "";
    private String user;
    private String password;
    private Properties properties = new Properties();

    /** Returns the first configured server name. */
    public String getServerName() {
        return serverNames[0];
    }

    /** Returns the stored server-name array. */
    public String[] getServerNames() {
        return serverNames;
    }

    /** Sets one server name; a null or empty name selects localhost. */
    public void setServerName(String name) {
        serverNames = new String[] {DsUrlSupport.serverNameOrDefault(name)};
    }

    /** Copies the server names, defaulting absent names to localhost. */
    public void setServerNames(String[] names) {
        serverNames = DsUrlSupport.normalizeServerNames(
            names == null || names.length == 0 ? null : names.clone());
    }

    /** Returns the first configured port, where zero means the default port. */
    public int getPortNumber() {
        return portNumbers[0];
    }

    /** Returns the stored port array. */
    public int[] getPortNumbers() {
        return portNumbers;
    }

    /** Sets one port, where zero means the default port. */
    public void setPortNumber(int port) {
        portNumbers = new int[] {port};
    }

    /** Copies the ports; a null or empty array sets one default port. */
    public void setPortNumbers(int[] ports) {
        portNumbers = ports == null || ports.length == 0 ? new int[] {0} : ports.clone();
    }

    /** Returns the configured database name. */
    public String getDatabaseName() {
        return databaseName;
    }

    /** Sets the database name for future connections. */
    public void setDatabaseName(String name) {
        databaseName = name;
    }

    /** Returns the configured connection user. */
    public String getUser() {
        return user;
    }

    /** Sets the user used by {@link #getConnection()}. */
    public void setUser(String user) {
        this.user = user;
    }

    /** Returns the configured connection password. */
    public String getPassword() {
        return password;
    }

    /** Sets the password used by {@link #getConnection()}. */
    public void setPassword(String password) {
        this.password = password;
    }

    /** Builds a JDBC URL without the bean's connection credentials. */
    public String getUrl() {
        return DsUrlSupport.buildUrl(serverNames, portNumbers, databaseName, properties);
    }

    /** Alias for {@link #getUrl()}. */
    public String getURL() {
        return getUrl();
    }

    /** Replaces the bean's state with the configuration parsed from a JDBC URL. */
    public void setUrl(String url) {
        Properties parsed = DriverUrl.parse(url, null);
        if (parsed == null) {
            throw new IllegalArgumentException(DsUrlSupport.INVALID_URL);
        }
        String[] names = remove(parsed, PGProperty.PG_HOST).split(",");
        int[] ports = DsUrlSupport.parsePorts(remove(parsed, PGProperty.PG_PORT), false);
        String database = remove(parsed, PGProperty.PG_DBNAME);
        String parsedUser = remove(parsed, PGProperty.USER);
        String parsedPassword = remove(parsed, PGProperty.PASSWORD);

        serverNames = names;
        portNumbers = ports;
        databaseName = database;
        user = parsedUser;
        password = parsedPassword;
        properties = parsed;
    }

    /** Alias for {@link #setUrl(String)}. */
    public void setURL(String url) {
        setUrl(url);
    }

    /** Returns the value of a named connection property. */
    public String getProperty(String name) throws SQLException {
        return getProperty(namedProperty(name));
    }

    /** Sets the value of a named connection property. */
    public void setProperty(String name, String value) throws SQLException {
        setProperty(namedProperty(name), value);
    }

    /** Returns the stored value, or the enum default for an absent generic property. */
    public String getProperty(PGProperty property) {
        return switch (property) {
            case PG_HOST -> String.join(",", serverNames);
            case PG_PORT -> DsUrlSupport.joinedPorts(portNumbers);
            case PG_DBNAME -> databaseName;
            case USER -> user;
            case PASSWORD -> password;
            default -> property.getOrDefault(properties);
        };
    }

    final boolean getBooleanProperty(PGProperty property) {
        return property.getBoolean(properties);
    }

    final int getIntProperty(PGProperty property) {
        return property.getIntNoCheck(properties);
    }

    final int getExplicitProtocolVersionProperty() {
        PGProperty property = PGProperty.PROTOCOL_VERSION;
        return property.isPresent(properties) ? getIntProperty(property) : 0;
    }

    final boolean hasLoadBalanceHostsProperty() {
        return PGProperty.LOAD_BALANCE_HOSTS.isPresent(properties);
    }

    /** Sets a connection property; null clears the value or resets the host or port list. */
    public void setProperty(PGProperty property, String value) {
        switch (property) {
            case PG_HOST -> serverNames =
                DsUrlSupport.normalizeServerNames(value == null ? null : value.split(","));
            case PG_PORT -> portNumbers = DsUrlSupport.parsePorts(value, true);
            case PG_DBNAME -> databaseName = value;
            case USER -> user = value;
            case PASSWORD -> password = value;
            default -> property.set(properties, value);
        }
    }

    /** Returns the description of this data source. */
    public abstract String getDescription();

    /** Opens a connection using the configured bean credentials. */
    public Connection getConnection() throws SQLException {
        return getConnection(user, password);
    }

    /** Opens a connection using only the supplied credentials, without modifying the bean. */
    public Connection getConnection(String user, String password) throws SQLException {
        String url = getUrl();
        Properties credentials = new Properties();
        if (user != null) {
            PGProperty.USER.set(credentials, user);
        }
        if (password != null) {
            PGProperty.PASSWORD.set(credentials, password);
        }
        return DriverManager.getConnection(url, credentials);
    }

    @Override
    public PrintWriter getLogWriter() {
        return null;
    }

    @Override
    public void setLogWriter(PrintWriter writer) {
        // No per-data-source log writer.
    }

    @Override
    public Logger getParentLogger() {
        return Logger.getLogger("org.stuntgres");
    }

    @Override
    public int getLoginTimeout() {
        return PGProperty.LOGIN_TIMEOUT.getIntNoCheck(properties);
    }

    @Override
    public void setLoginTimeout(int seconds) {
        PGProperty.LOGIN_TIMEOUT.set(properties, seconds);
    }

    /** Returns the {@code allowEncodingChanges} property. */
    public boolean getAllowEncodingChanges() {
        return getBooleanProperty(PGProperty.ALLOW_ENCODING_CHANGES);
    }

    /** Returns the {@code allowEncodingChanges} property. */
    public boolean isAllowEncodingChanges() {
        return getBooleanProperty(PGProperty.ALLOW_ENCODING_CHANGES);
    }

    /** Sets the {@code allowEncodingChanges} property. */
    public void setAllowEncodingChanges(boolean allow) {
        setProperty(PGProperty.ALLOW_ENCODING_CHANGES, Boolean.toString(allow));
    }

    /** Returns the {@code ApplicationName} property. */
    public String getApplicationName() {
        return getProperty(PGProperty.APPLICATION_NAME);
    }

    /** Sets the {@code ApplicationName} property. */
    public void setApplicationName(String applicationName) {
        setProperty(PGProperty.APPLICATION_NAME, applicationName);
    }

    /** Returns the {@code autosave} property as an {@link AutoSave} policy. */
    public AutoSave getAutosave() {
        return AutoSave.of(getProperty(PGProperty.AUTOSAVE));
    }

    /** Sets the {@code autosave} property. */
    public void setAutosave(AutoSave autoSave) {
        setProperty(PGProperty.AUTOSAVE, autoSave.value());
    }

    /** Returns the {@code cleanupSavepoints} property. */
    public boolean getCleanupSavepoints() {
        return getBooleanProperty(PGProperty.CLEANUP_SAVEPOINTS);
    }

    /** Returns the {@code cleanupSavepoints} property. */
    public boolean isCleanupSavePoints() {
        return getBooleanProperty(PGProperty.CLEANUP_SAVEPOINTS);
    }

    /** Sets the {@code cleanupSavepoints} property. */
    public void setCleanupSavePoints(boolean cleanupSavepoints) {
        setProperty(PGProperty.CLEANUP_SAVEPOINTS, Boolean.toString(cleanupSavepoints));
    }

    /** Sets the {@code cleanupSavepoints} property. */
    public void setCleanupSavepoints(boolean cleanupSavepoints) {
        setProperty(PGProperty.CLEANUP_SAVEPOINTS, Boolean.toString(cleanupSavepoints));
    }

    /** Returns the {@code convertBooleanToNumeric} property. */
    public boolean getConvertBooleanToNumeric() {
        return getBooleanProperty(PGProperty.CONVERT_BOOLEAN_TO_NUMERIC);
    }

    /** Sets the {@code convertBooleanToNumeric} property. */
    public void setConvertBooleanToNumeric(boolean convertBooleanToNumeric) {
        setProperty(PGProperty.CONVERT_BOOLEAN_TO_NUMERIC,
            Boolean.toString(convertBooleanToNumeric));
    }

    /** Returns the {@code currentSchema} property. */
    public String getCurrentSchema() {
        return getProperty(PGProperty.CURRENT_SCHEMA);
    }

    /** Sets the {@code currentSchema} property. */
    public void setCurrentSchema(String currentSchema) {
        setProperty(PGProperty.CURRENT_SCHEMA, currentSchema);
    }

    /** Returns the {@code defaultRowFetchSize} property. */
    public int getDefaultRowFetchSize() {
        return getIntProperty(PGProperty.DEFAULT_ROW_FETCH_SIZE);
    }

    /** Sets the {@code defaultRowFetchSize} property. */
    public void setDefaultRowFetchSize(int fetchSize) {
        setProperty(PGProperty.DEFAULT_ROW_FETCH_SIZE, Integer.toString(fetchSize));
    }

    /** Returns the {@code disableColumnSanitiser} property. */
    public boolean getDisableColumnSanitiser() {
        return getBooleanProperty(PGProperty.DISABLE_COLUMN_SANITISER);
    }

    /** Returns the {@code disableColumnSanitiser} property. */
    public boolean isColumnSanitiserDisabled() {
        return getBooleanProperty(PGProperty.DISABLE_COLUMN_SANITISER);
    }

    /** Returns the {@code disableColumnSanitiser} property. */
    public boolean isDisableColumnSanitiser() {
        return getBooleanProperty(PGProperty.DISABLE_COLUMN_SANITISER);
    }

    /** Sets the {@code disableColumnSanitiser} property. */
    public void setDisableColumnSanitiser(boolean disableColumnSanitiser) {
        setProperty(PGProperty.DISABLE_COLUMN_SANITISER, Boolean.toString(disableColumnSanitiser));
    }

    /** Returns the {@code escapeSyntaxCallMode} property. */
    public String getEscapeSyntaxCallMode() {
        return getProperty(PGProperty.ESCAPE_SYNTAX_CALL_MODE);
    }

    /** Sets the {@code escapeSyntaxCallMode} property. */
    public void setEscapeSyntaxCallMode(String callMode) {
        setProperty(PGProperty.ESCAPE_SYNTAX_CALL_MODE, callMode);
    }

    /** Returns the {@code hideUnprivilegedObjects} property. */
    public boolean getHideUnprivilegedObjects() {
        return getBooleanProperty(PGProperty.HIDE_UNPRIVILEGED_OBJECTS);
    }

    /** Sets the {@code hideUnprivilegedObjects} property. */
    public void setHideUnprivilegedObjects(boolean hideUnprivileged) {
        setProperty(PGProperty.HIDE_UNPRIVILEGED_OBJECTS, Boolean.toString(hideUnprivileged));
    }

    /** Returns the {@code logServerErrorDetail} property. */
    public boolean getLogServerErrorDetail() {
        return getBooleanProperty(PGProperty.LOG_SERVER_ERROR_DETAIL);
    }

    /** Sets the {@code logServerErrorDetail} property. */
    public void setLogServerErrorDetail(boolean enabled) {
        setProperty(PGProperty.LOG_SERVER_ERROR_DETAIL, Boolean.toString(enabled));
    }

    /** Returns the {@code options} property. */
    public String getOptions() {
        return getProperty(PGProperty.OPTIONS);
    }

    /** Sets the {@code options} property. */
    public void setOptions(String options) {
        setProperty(PGProperty.OPTIONS, options);
    }

    /** Returns the {@code queryTimeout} property. */
    public int getQueryTimeout() {
        return getIntProperty(PGProperty.QUERY_TIMEOUT);
    }

    /** Sets the {@code queryTimeout} property. */
    public void setQueryTimeout(int seconds) {
        setProperty(PGProperty.QUERY_TIMEOUT, Integer.toString(seconds));
    }

    /** Returns the {@code quoteReturningIdentifiers} property. */
    public boolean getQuoteReturningIdentifiers() {
        return getBooleanProperty(PGProperty.QUOTE_RETURNING_IDENTIFIERS);
    }

    /** Sets the {@code quoteReturningIdentifiers} property. */
    public void setQuoteReturningIdentifiers(boolean quoteIdentifiers) {
        setProperty(PGProperty.QUOTE_RETURNING_IDENTIFIERS, Boolean.toString(quoteIdentifiers));
    }

    /** Returns the {@code readOnly} property. */
    public boolean getReadOnly() {
        return getBooleanProperty(PGProperty.READ_ONLY);
    }

    /** Returns the {@code readOnly} property. */
    public boolean isReadOnly() {
        return getBooleanProperty(PGProperty.READ_ONLY);
    }

    /** Sets the {@code readOnly} property. */
    public void setReadOnly(boolean readOnly) {
        setProperty(PGProperty.READ_ONLY, Boolean.toString(readOnly));
    }

    /** Returns the {@code readOnlyMode} property. */
    public String getReadOnlyMode() {
        return getProperty(PGProperty.READ_ONLY_MODE);
    }

    /** Sets the {@code readOnlyMode} property. */
    public void setReadOnlyMode(String mode) {
        setProperty(PGProperty.READ_ONLY_MODE, mode);
    }

    /** Returns the {@code stringtype} property. */
    public String getStringType() {
        return getProperty(PGProperty.STRING_TYPE);
    }

    /** Sets the {@code stringtype} property. */
    public void setStringType(String stringType) {
        setProperty(PGProperty.STRING_TYPE, stringType);
    }

    /** Returns the {@code xmlFactoryFactory} property. */
    public String getXmlFactoryFactory() {
        return getProperty(PGProperty.XML_FACTORY_FACTORY);
    }

    /** Sets the {@code xmlFactoryFactory} property. */
    public void setXmlFactoryFactory(String xmlFactoryFactory) {
        setProperty(PGProperty.XML_FACTORY_FACTORY, xmlFactoryFactory);
    }

    /** Returns the {@code authenticationPluginClassName} property. */
    public String getAuthenticationPluginClassName() {
        return getProperty(PGProperty.AUTHENTICATION_PLUGIN_CLASS_NAME);
    }

    /** Sets the {@code authenticationPluginClassName} property. */
    public void setAuthenticationPluginClassName(String className) {
        setProperty(PGProperty.AUTHENTICATION_PLUGIN_CLASS_NAME, className);
    }

    /** Returns the {@code channelBinding} property. */
    public String getChannelBinding() {
        return getProperty(PGProperty.CHANNEL_BINDING);
    }

    /** Sets the {@code channelBinding} property. */
    public void setChannelBinding(String channelBinding) {
        setProperty(PGProperty.CHANNEL_BINDING, channelBinding);
    }

    /** Returns the {@code gssEncMode} property. */
    public String getGssEncMode() {
        return getProperty(PGProperty.GSS_ENC_MODE);
    }

    /** Sets the {@code gssEncMode} property. */
    public void setGssEncMode(String mode) {
        setProperty(PGProperty.GSS_ENC_MODE, mode);
    }

    /** Returns the {@code gsslib} property. */
    public String getGssLib() {
        return getProperty(PGProperty.GSS_LIB);
    }

    /** Sets the {@code gsslib} property. */
    public void setGssLib(String lib) {
        setProperty(PGProperty.GSS_LIB, lib);
    }

    /** Returns the {@code gssResponseTimeout} property. */
    public int getGssResponseTimeout() {
        return getIntProperty(PGProperty.GSS_RESPONSE_TIMEOUT);
    }

    /** Sets the {@code gssResponseTimeout} property. */
    public void setGssResponseTimeout(int gssResponseTimeout) {
        setProperty(PGProperty.GSS_RESPONSE_TIMEOUT, Integer.toString(gssResponseTimeout));
    }

    /** Returns the {@code gssUseDefaultCreds} property. */
    public boolean getGssUseDefaultCreds() {
        return getBooleanProperty(PGProperty.GSS_USE_DEFAULT_CREDS);
    }

    /** Sets the {@code gssUseDefaultCreds} property. */
    public void setGssUseDefaultCreds(boolean gssUseDefaultCreds) {
        setProperty(PGProperty.GSS_USE_DEFAULT_CREDS, Boolean.toString(gssUseDefaultCreds));
    }

    /** Returns the {@code jaasApplicationName} property. */
    public String getJaasApplicationName() {
        return getProperty(PGProperty.JAAS_APPLICATION_NAME);
    }

    /** Sets the {@code jaasApplicationName} property. */
    public void setJaasApplicationName(String name) {
        setProperty(PGProperty.JAAS_APPLICATION_NAME, name);
    }

    /** Returns the {@code jaasLogin} property. */
    public boolean getJaasLogin() {
        return getBooleanProperty(PGProperty.JAAS_LOGIN);
    }

    /** Sets the {@code jaasLogin} property. */
    public void setJaasLogin(boolean doLogin) {
        setProperty(PGProperty.JAAS_LOGIN, Boolean.toString(doLogin));
    }

    /** Returns the {@code kerberosServerName} property. */
    public String getKerberosServerName() {
        return getProperty(PGProperty.KERBEROS_SERVER_NAME);
    }

    /** Sets the {@code kerberosServerName} property. */
    public void setKerberosServerName(String serverName) {
        setProperty(PGProperty.KERBEROS_SERVER_NAME, serverName);
    }

    /** Returns the {@code pemKeyAlgorithm} property. */
    public String getPemKeyAlgo() {
        return getProperty(PGProperty.PEM_KEY_ALGORITHM);
    }

    /** Returns the {@code pemKeyAlgorithm} property. */
    public String getPemKeyAlgorithm() {
        return getProperty(PGProperty.PEM_KEY_ALGORITHM);
    }

    /** Sets the {@code pemKeyAlgorithm} property. */
    public void setPemKeyAlgo(String algorithm) {
        setProperty(PGProperty.PEM_KEY_ALGORITHM, algorithm);
    }

    /** Sets the {@code pemKeyAlgorithm} property. */
    public void setPemKeyAlgorithm(String algorithm) {
        setProperty(PGProperty.PEM_KEY_ALGORITHM, algorithm);
    }

    /** Returns the {@code requireAuth} property. */
    public String getRequireAuth() {
        return getProperty(PGProperty.REQUIRE_AUTH);
    }

    /** Sets the {@code requireAuth} property. */
    public void setRequireAuth(String requireAuth) {
        setProperty(PGProperty.REQUIRE_AUTH, requireAuth);
    }

    /** Returns the {@code scramMaxIterations} property. */
    public int getScramMaxIterations() {
        return getIntProperty(PGProperty.SCRAM_MAX_ITERATIONS);
    }

    /** Sets the {@code scramMaxIterations} property. */
    public void setScramMaxIterations(int scramMaxIterations) {
        setProperty(PGProperty.SCRAM_MAX_ITERATIONS, Integer.toString(scramMaxIterations));
    }

    /** Returns the {@code ssl} property. */
    public boolean getSsl() {
        return getBooleanProperty(PGProperty.SSL);
    }

    /** Returns the {@code ssl} property. */
    public boolean isSsl() {
        return getBooleanProperty(PGProperty.SSL);
    }

    /** Sets the {@code ssl} property. */
    public void setSsl(boolean enabled) {
        setProperty(PGProperty.SSL, Boolean.toString(enabled));
    }

    /** Returns the {@code sslcert} property. */
    public String getSslCert() {
        return getProperty(PGProperty.SSL_CERT);
    }

    /** Returns the {@code sslcert} property. */
    public String getSslcert() {
        return getProperty(PGProperty.SSL_CERT);
    }

    /** Sets the {@code sslcert} property. */
    public void setSslCert(String file) {
        setProperty(PGProperty.SSL_CERT, file);
    }

    /** Sets the {@code sslcert} property. */
    public void setSslcert(String file) {
        setProperty(PGProperty.SSL_CERT, file);
    }

    /** Returns the {@code sslfactory} property. */
    public String getSslfactory() {
        return getProperty(PGProperty.SSL_FACTORY);
    }

    /** Sets the {@code sslfactory} property. */
    public void setSslfactory(String classname) {
        setProperty(PGProperty.SSL_FACTORY, classname);
    }

    /** Returns the {@code sslfactoryarg} property. */
    public String getSslFactoryArg() {
        return getProperty(PGProperty.SSL_FACTORY_ARG);
    }

    /** Returns the {@code sslfactoryarg} property. */
    public String getSslfactoryarg() {
        return getProperty(PGProperty.SSL_FACTORY_ARG);
    }

    /** Sets the {@code sslfactoryarg} property. */
    public void setSslFactoryArg(String arg) {
        setProperty(PGProperty.SSL_FACTORY_ARG, arg);
    }

    /** Sets the {@code sslfactoryarg} property. */
    public void setSslfactoryarg(String arg) {
        setProperty(PGProperty.SSL_FACTORY_ARG, arg);
    }

    /** Returns the {@code sslhostnameverifier} property. */
    public String getSslHostnameVerifier() {
        return getProperty(PGProperty.SSL_HOSTNAME_VERIFIER);
    }

    /** Returns the {@code sslhostnameverifier} property. */
    public String getSslhostnameverifier() {
        return getProperty(PGProperty.SSL_HOSTNAME_VERIFIER);
    }

    /** Sets the {@code sslhostnameverifier} property. */
    public void setSslHostnameVerifier(String className) {
        setProperty(PGProperty.SSL_HOSTNAME_VERIFIER, className);
    }

    /** Sets the {@code sslhostnameverifier} property. */
    public void setSslhostnameverifier(String className) {
        setProperty(PGProperty.SSL_HOSTNAME_VERIFIER, className);
    }

    /** Returns the {@code sslkey} property. */
    public String getSslKey() {
        return getProperty(PGProperty.SSL_KEY);
    }

    /** Returns the {@code sslkey} property. */
    public String getSslkey() {
        return getProperty(PGProperty.SSL_KEY);
    }

    /** Sets the {@code sslkey} property. */
    public void setSslKey(String file) {
        setProperty(PGProperty.SSL_KEY, file);
    }

    /** Sets the {@code sslkey} property. */
    public void setSslkey(String file) {
        setProperty(PGProperty.SSL_KEY, file);
    }

    /** Returns the {@code sslmode} property. */
    public String getSslMode() {
        return getProperty(PGProperty.SSL_MODE);
    }

    /** Returns the {@code sslmode} property. */
    public String getSslmode() {
        return getProperty(PGProperty.SSL_MODE);
    }

    /** Sets the {@code sslmode} property. */
    public void setSslMode(String mode) {
        setProperty(PGProperty.SSL_MODE, mode);
    }

    /** Sets the {@code sslmode} property. */
    public void setSslmode(String mode) {
        setProperty(PGProperty.SSL_MODE, mode);
    }

    /** Returns the {@code sslNegotiation} property. */
    public String getSslNegotiation() {
        return getProperty(PGProperty.SSL_NEGOTIATION);
    }

    /** Sets the {@code sslNegotiation} property. */
    public void setSslNegotiation(String sslNegotiation) {
        setProperty(PGProperty.SSL_NEGOTIATION, sslNegotiation);
    }

    /** Returns the {@code sslpassword} property. */
    public String getSslPassword() {
        return getProperty(PGProperty.SSL_PASSWORD);
    }

    /** Returns the {@code sslpassword} property. */
    public String getSslpassword() {
        return getProperty(PGProperty.SSL_PASSWORD);
    }

    /** Sets the {@code sslpassword} property. */
    public void setSslPassword(String password) {
        setProperty(PGProperty.SSL_PASSWORD, password);
    }

    /** Sets the {@code sslpassword} property. */
    public void setSslpassword(String sslpassword) {
        setProperty(PGProperty.SSL_PASSWORD, sslpassword);
    }

    /** Returns the {@code sslpasswordcallback} property. */
    public String getSslPasswordCallback() {
        return getProperty(PGProperty.SSL_PASSWORD_CALLBACK);
    }

    /** Returns the {@code sslpasswordcallback} property. */
    public String getSslpasswordcallback() {
        return getProperty(PGProperty.SSL_PASSWORD_CALLBACK);
    }

    /** Sets the {@code sslpasswordcallback} property. */
    public void setSslPasswordCallback(String className) {
        setProperty(PGProperty.SSL_PASSWORD_CALLBACK, className);
    }

    /** Sets the {@code sslpasswordcallback} property. */
    public void setSslpasswordcallback(String className) {
        setProperty(PGProperty.SSL_PASSWORD_CALLBACK, className);
    }

    /** Returns the {@code sslResponseTimeout} property. */
    public int getSslResponseTimeout() {
        return getIntProperty(PGProperty.SSL_RESPONSE_TIMEOUT);
    }

    /** Sets the {@code sslResponseTimeout} property. */
    public void setSslResponseTimeout(int sslResponseTimeout) {
        setProperty(PGProperty.SSL_RESPONSE_TIMEOUT, Integer.toString(sslResponseTimeout));
    }

    /** Returns the {@code sslrootcert} property. */
    public String getSslRootCert() {
        return getProperty(PGProperty.SSL_ROOT_CERT);
    }

    /** Returns the {@code sslrootcert} property. */
    public String getSslrootcert() {
        return getProperty(PGProperty.SSL_ROOT_CERT);
    }

    /** Sets the {@code sslrootcert} property. */
    public void setSslRootCert(String file) {
        setProperty(PGProperty.SSL_ROOT_CERT, file);
    }

    /** Sets the {@code sslrootcert} property. */
    public void setSslrootcert(String file) {
        setProperty(PGProperty.SSL_ROOT_CERT, file);
    }

    /** Returns the {@code sspiServiceClass} property. */
    public String getSspiServiceClass() {
        return getProperty(PGProperty.SSPI_SERVICE_CLASS);
    }

    /** Sets the {@code sspiServiceClass} property. */
    public void setSspiServiceClass(String serviceClass) {
        setProperty(PGProperty.SSPI_SERVICE_CLASS, serviceClass);
    }

    /** Returns the {@code useSpnego} property. */
    public boolean getUseSpNego() {
        return getBooleanProperty(PGProperty.USE_SPNEGO);
    }

    /** Sets the {@code useSpnego} property. */
    public void setUseSpNego(boolean use) {
        setProperty(PGProperty.USE_SPNEGO, Boolean.toString(use));
    }

    /** Returns the {@code adaptiveFetch} property. */
    public boolean getAdaptiveFetch() {
        return getBooleanProperty(PGProperty.ADAPTIVE_FETCH);
    }

    /** Sets the {@code adaptiveFetch} property. */
    public void setAdaptiveFetch(boolean adaptiveFetch) {
        setProperty(PGProperty.ADAPTIVE_FETCH, Boolean.toString(adaptiveFetch));
    }

    /** Returns the {@code adaptiveFetchMaximum} property. */
    public int getAdaptiveFetchMaximum() {
        return getIntProperty(PGProperty.ADAPTIVE_FETCH_MAXIMUM);
    }

    /** Sets the {@code adaptiveFetchMaximum} property. */
    public void setAdaptiveFetchMaximum(int adaptiveFetchMaximum) {
        setProperty(PGProperty.ADAPTIVE_FETCH_MAXIMUM, Integer.toString(adaptiveFetchMaximum));
    }

    /** Returns the {@code adaptiveFetchMinimum} property. */
    public int getAdaptiveFetchMinimum() {
        return getIntProperty(PGProperty.ADAPTIVE_FETCH_MINIMUM);
    }

    /** Sets the {@code adaptiveFetchMinimum} property. */
    public void setAdaptiveFetchMinimum(int adaptiveFetchMinimum) {
        setProperty(PGProperty.ADAPTIVE_FETCH_MINIMUM, Integer.toString(adaptiveFetchMinimum));
    }

    /** Returns the {@code assumeMinServerVersion} property. */
    public String getAssumeMinServerVersion() {
        return getProperty(PGProperty.ASSUME_MIN_SERVER_VERSION);
    }

    /** Sets the {@code assumeMinServerVersion} property. */
    public void setAssumeMinServerVersion(String minVersion) {
        setProperty(PGProperty.ASSUME_MIN_SERVER_VERSION, minVersion);
    }

    /** Returns the {@code binaryTransfer} property. */
    public boolean getBinaryTransfer() {
        return getBooleanProperty(PGProperty.BINARY_TRANSFER);
    }

    /** Sets the {@code binaryTransfer} property. */
    public void setBinaryTransfer(boolean enabled) {
        setProperty(PGProperty.BINARY_TRANSFER, Boolean.toString(enabled));
    }

    /** Returns the {@code binaryTransferDisable} property. */
    public String getBinaryTransferDisable() {
        return getProperty(PGProperty.BINARY_TRANSFER_DISABLE);
    }

    /** Sets the {@code binaryTransferDisable} property. */
    public void setBinaryTransferDisable(String oidList) {
        setProperty(PGProperty.BINARY_TRANSFER_DISABLE, oidList);
    }

    /** Returns the {@code binaryTransferEnable} property. */
    public String getBinaryTransferEnable() {
        return getProperty(PGProperty.BINARY_TRANSFER_ENABLE);
    }

    /** Sets the {@code binaryTransferEnable} property. */
    public void setBinaryTransferEnable(String oidList) {
        setProperty(PGProperty.BINARY_TRANSFER_ENABLE, oidList);
    }

    /** Returns the {@code cancelSignalTimeout} property. */
    public int getCancelSignalTimeout() {
        return getIntProperty(PGProperty.CANCEL_SIGNAL_TIMEOUT);
    }

    /** Sets the {@code cancelSignalTimeout} property. */
    public void setCancelSignalTimeout(int seconds) {
        setProperty(PGProperty.CANCEL_SIGNAL_TIMEOUT, Integer.toString(seconds));
    }

    /** Returns the {@code classLoaderStrategy} property. */
    public String getClassLoaderStrategy() {
        return getProperty(PGProperty.CLASS_LOADER_STRATEGY);
    }

    /** Sets the {@code classLoaderStrategy} property. */
    public void setClassLoaderStrategy(String classLoaderStrategy) {
        setProperty(PGProperty.CLASS_LOADER_STRATEGY, classLoaderStrategy);
    }

    /** Returns the {@code connectExecutor} property. */
    public String getConnectExecutor() {
        return getProperty(PGProperty.CONNECT_EXECUTOR);
    }

    /** Sets the {@code connectExecutor} property. */
    public void setConnectExecutor(String connectExecutor) {
        setProperty(PGProperty.CONNECT_EXECUTOR, connectExecutor);
    }

    /** Returns the {@code connectExecutorArg} property. */
    public String getConnectExecutorArg() {
        return getProperty(PGProperty.CONNECT_EXECUTOR_ARG);
    }

    /** Sets the {@code connectExecutorArg} property. */
    public void setConnectExecutorArg(String connectExecutorArg) {
        setProperty(PGProperty.CONNECT_EXECUTOR_ARG, connectExecutorArg);
    }

    /** Returns the {@code connectTimeout} property. */
    public int getConnectTimeout() {
        return getIntProperty(PGProperty.CONNECT_TIMEOUT);
    }

    /** Sets the {@code connectTimeout} property. */
    public void setConnectTimeout(int connectTimeout) {
        setProperty(PGProperty.CONNECT_TIMEOUT, Integer.toString(connectTimeout));
    }

    /** Returns the {@code databaseMetadataCacheFields} property. */
    public int getDatabaseMetadataCacheFields() {
        return getIntProperty(PGProperty.DATABASE_METADATA_CACHE_FIELDS);
    }

    /** Sets the {@code databaseMetadataCacheFields} property. */
    public void setDatabaseMetadataCacheFields(int cacheSize) {
        setProperty(PGProperty.DATABASE_METADATA_CACHE_FIELDS, Integer.toString(cacheSize));
    }

    /** Returns the {@code databaseMetadataCacheFieldsMiB} property. */
    public int getDatabaseMetadataCacheFieldsMiB() {
        return getIntProperty(PGProperty.DATABASE_METADATA_CACHE_FIELDS_MIB);
    }

    /** Sets the {@code databaseMetadataCacheFieldsMiB} property. */
    public void setDatabaseMetadataCacheFieldsMiB(int cacheSize) {
        setProperty(PGProperty.DATABASE_METADATA_CACHE_FIELDS_MIB, Integer.toString(cacheSize));
    }

    /** Returns the {@code flushCacheOnDdl} property. */
    public boolean getFlushCacheOnDdl() {
        return getBooleanProperty(PGProperty.FLUSH_CACHE_ON_DDL);
    }

    /** Sets the {@code flushCacheOnDdl} property. */
    public void setFlushCacheOnDdl(boolean flushCacheOnDdl) {
        setProperty(PGProperty.FLUSH_CACHE_ON_DDL, Boolean.toString(flushCacheOnDdl));
    }

    /** Returns the {@code groupStartupParameters} property. */
    public boolean getGroupStartupParameters() {
        return getBooleanProperty(PGProperty.GROUP_STARTUP_PARAMETERS);
    }

    /** Sets the {@code groupStartupParameters} property. */
    public void setGroupStartupParameters(boolean groupStartupParameters) {
        setProperty(PGProperty.GROUP_STARTUP_PARAMETERS, Boolean.toString(groupStartupParameters));
    }

    /** Returns the {@code hostRecheckSeconds} property. */
    public int getHostRecheckSeconds() {
        return getIntProperty(PGProperty.HOST_RECHECK_SECONDS);
    }

    /** Sets the {@code hostRecheckSeconds} property. */
    public void setHostRecheckSeconds(int hostRecheckSeconds) {
        setProperty(PGProperty.HOST_RECHECK_SECONDS, Integer.toString(hostRecheckSeconds));
    }

    /** Returns whether the {@code loadBalanceHosts} property is set. */
    public boolean getLoadBalanceHosts() {
        return hasLoadBalanceHostsProperty();
    }

    /** Returns whether the {@code loadBalanceHosts} property is set. */
    public boolean isLoadBalanceHosts() {
        return hasLoadBalanceHostsProperty();
    }

    /** Sets the {@code loadBalanceHosts} property. */
    public void setLoadBalanceHosts(boolean loadBalanceHosts) {
        setProperty(PGProperty.LOAD_BALANCE_HOSTS, Boolean.toString(loadBalanceHosts));
    }

    /** Returns the {@code localSocketAddress} property. */
    public String getLocalSocketAddress() {
        return getProperty(PGProperty.LOCAL_SOCKET_ADDRESS);
    }

    /** Sets the {@code localSocketAddress} property. */
    public void setLocalSocketAddress(String localSocketAddress) {
        setProperty(PGProperty.LOCAL_SOCKET_ADDRESS, localSocketAddress);
    }

    /** Returns the raw {@code loggerFile} property, or null if unset. */
    public String getLoggerFile() {
        return getProperty(PGProperty.LOGGER_FILE);
    }

    /** Sets the {@code loggerFile} property. */
    public void setLoggerFile(String loggerFile) {
        setProperty(PGProperty.LOGGER_FILE, loggerFile);
    }

    /** Returns the {@code loggerLevel} property. */
    public String getLoggerLevel() {
        return getProperty(PGProperty.LOGGER_LEVEL);
    }

    /** Sets the {@code loggerLevel} property. */
    public void setLoggerLevel(String loggerLevel) {
        setProperty(PGProperty.LOGGER_LEVEL, loggerLevel);
    }

    /** Returns the {@code logUnclosedConnections} property. */
    public boolean getLogUnclosedConnections() {
        return getBooleanProperty(PGProperty.LOG_UNCLOSED_CONNECTIONS);
    }

    /** Returns the {@code logUnclosedConnections} property. */
    public boolean isLogUnclosedConnections() {
        return getBooleanProperty(PGProperty.LOG_UNCLOSED_CONNECTIONS);
    }

    /** Sets the {@code logUnclosedConnections} property. */
    public void setLogUnclosedConnections(boolean enabled) {
        setProperty(PGProperty.LOG_UNCLOSED_CONNECTIONS, Boolean.toString(enabled));
    }

    /** Returns the {@code maxResultBuffer} property. */
    public String getMaxResultBuffer() {
        return getProperty(PGProperty.MAX_RESULT_BUFFER);
    }

    /** Sets the {@code maxResultBuffer} property. */
    public void setMaxResultBuffer(String maxResultBuffer) {
        setProperty(PGProperty.MAX_RESULT_BUFFER, maxResultBuffer);
    }

    /** Returns the {@code maxSendBufferSize} property. */
    public int getMaxSendBufferSize() {
        return getIntProperty(PGProperty.MAX_SEND_BUFFER_SIZE);
    }

    /** Sets the {@code maxSendBufferSize} property. */
    public void setMaxSendBufferSize(int nbytes) {
        setProperty(PGProperty.MAX_SEND_BUFFER_SIZE, Integer.toString(nbytes));
    }

    /** Returns the {@code preferQueryMode} property as a {@link PreferQueryMode}. */
    public PreferQueryMode getPreferQueryMode() {
        return PreferQueryMode.of(getProperty(PGProperty.PREFER_QUERY_MODE));
    }

    /** Sets the {@code preferQueryMode} property. */
    public void setPreferQueryMode(PreferQueryMode preferQueryMode) {
        setProperty(PGProperty.PREFER_QUERY_MODE, preferQueryMode.value());
    }

    /** Returns the {@code preparedStatementCacheQueries} property. */
    public int getPreparedStatementCacheQueries() {
        return getIntProperty(PGProperty.PREPARED_STATEMENT_CACHE_QUERIES);
    }

    /** Sets the {@code preparedStatementCacheQueries} property. */
    public void setPreparedStatementCacheQueries(int cacheSize) {
        setProperty(PGProperty.PREPARED_STATEMENT_CACHE_QUERIES, Integer.toString(cacheSize));
    }

    /** Returns the {@code preparedStatementCacheSizeMiB} property. */
    public int getPreparedStatementCacheSizeMiB() {
        return getIntProperty(PGProperty.PREPARED_STATEMENT_CACHE_SIZE_MIB);
    }

    /** Sets the {@code preparedStatementCacheSizeMiB} property. */
    public void setPreparedStatementCacheSizeMiB(int cacheSize) {
        setProperty(PGProperty.PREPARED_STATEMENT_CACHE_SIZE_MIB, Integer.toString(cacheSize));
    }

    /** Returns the {@code prepareThreshold} property. */
    public int getPrepareThreshold() {
        return getIntProperty(PGProperty.PREPARE_THRESHOLD);
    }

    /** Sets the {@code prepareThreshold} property. */
    public void setPrepareThreshold(int count) {
        setProperty(PGProperty.PREPARE_THRESHOLD, Integer.toString(count));
    }

    /** Returns the explicit {@code protocolVersion} property, or zero if unset. */
    public int getProtocolVersion() {
        return getExplicitProtocolVersionProperty();
    }

    /** Sets the {@code protocolVersion} property, or clears it for zero. */
    public void setProtocolVersion(int protocolVersion) {
        setProperty(PGProperty.PROTOCOL_VERSION,
            protocolVersion == 0 ? null : Integer.toString(protocolVersion));
    }

    /** Returns the {@code receiveBufferSize} property. */
    public int getReceiveBufferSize() {
        return getIntProperty(PGProperty.RECEIVE_BUFFER_SIZE);
    }

    /** Returns the {@code receiveBufferSize} property. */
    public int getRecvBufferSize() {
        return getIntProperty(PGProperty.RECEIVE_BUFFER_SIZE);
    }

    /** Sets the {@code receiveBufferSize} property. */
    public void setReceiveBufferSize(int nbytes) {
        setProperty(PGProperty.RECEIVE_BUFFER_SIZE, Integer.toString(nbytes));
    }

    /** Sets the {@code receiveBufferSize} property. */
    public void setRecvBufferSize(int nbytes) {
        setProperty(PGProperty.RECEIVE_BUFFER_SIZE, Integer.toString(nbytes));
    }

    /** Returns the {@code replication} property. */
    public String getReplication() {
        return getProperty(PGProperty.REPLICATION);
    }

    /** Sets the {@code replication} property. */
    public void setReplication(String replication) {
        setProperty(PGProperty.REPLICATION, replication);
    }

    /** Returns the {@code reWriteBatchedInserts} property. */
    public boolean getReWriteBatchedInserts() {
        return getBooleanProperty(PGProperty.REWRITE_BATCHED_INSERTS);
    }

    /** Returns the {@code reWriteBatchedInserts} property. */
    public boolean isReWriteBatchedInserts() {
        return getBooleanProperty(PGProperty.REWRITE_BATCHED_INSERTS);
    }

    /** Sets the {@code reWriteBatchedInserts} property. */
    public void setReWriteBatchedInserts(boolean reWrite) {
        setProperty(PGProperty.REWRITE_BATCHED_INSERTS, Boolean.toString(reWrite));
    }

    /** Returns the {@code reWriteBatchedInsertsSize} property. */
    public int getReWriteBatchedInsertsSize() {
        return getIntProperty(PGProperty.REWRITE_BATCHED_INSERTS_SIZE);
    }

    /** Sets the {@code reWriteBatchedInsertsSize} property. */
    public void setReWriteBatchedInsertsSize(int size) {
        setProperty(PGProperty.REWRITE_BATCHED_INSERTS_SIZE, Integer.toString(size));
    }

    /** Returns the {@code sendBufferSize} property. */
    public int getSendBufferSize() {
        return getIntProperty(PGProperty.SEND_BUFFER_SIZE);
    }

    /** Sets the {@code sendBufferSize} property. */
    public void setSendBufferSize(int nbytes) {
        setProperty(PGProperty.SEND_BUFFER_SIZE, Integer.toString(nbytes));
    }

    /** Returns the {@code socketFactory} property. */
    public String getSocketFactory() {
        return getProperty(PGProperty.SOCKET_FACTORY);
    }

    /** Sets the {@code socketFactory} property. */
    public void setSocketFactory(String socketFactoryClassName) {
        setProperty(PGProperty.SOCKET_FACTORY, socketFactoryClassName);
    }

    /** Returns the {@code socketFactoryArg} property. */
    public String getSocketFactoryArg() {
        return getProperty(PGProperty.SOCKET_FACTORY_ARG);
    }

    /** Sets the {@code socketFactoryArg} property. */
    public void setSocketFactoryArg(String socketFactoryArg) {
        setProperty(PGProperty.SOCKET_FACTORY_ARG, socketFactoryArg);
    }

    /** Returns the {@code socketTimeout} property. */
    public int getSocketTimeout() {
        return getIntProperty(PGProperty.SOCKET_TIMEOUT);
    }

    /** Sets the {@code socketTimeout} property. */
    public void setSocketTimeout(int seconds) {
        setProperty(PGProperty.SOCKET_TIMEOUT, Integer.toString(seconds));
    }

    /** Returns the {@code targetServerType} property. */
    public String getTargetServerType() {
        return getProperty(PGProperty.TARGET_SERVER_TYPE);
    }

    /** Sets the {@code targetServerType} property. */
    public void setTargetServerType(String targetServerType) {
        setProperty(PGProperty.TARGET_SERVER_TYPE, targetServerType);
    }

    /** Returns the {@code tcpKeepAlive} property. */
    public boolean getTcpKeepAlive() {
        return getBooleanProperty(PGProperty.TCP_KEEP_ALIVE);
    }

    /** Returns the {@code tcpKeepAlive} property. */
    public boolean isTcpKeepAlive() {
        return getBooleanProperty(PGProperty.TCP_KEEP_ALIVE);
    }

    /** Sets the {@code tcpKeepAlive} property. */
    public void setTcpKeepAlive(boolean enabled) {
        setProperty(PGProperty.TCP_KEEP_ALIVE, Boolean.toString(enabled));
    }

    /** Returns the {@code tcpNoDelay} property. */
    public boolean getTcpNoDelay() {
        return getBooleanProperty(PGProperty.TCP_NO_DELAY);
    }

    /** Sets the {@code tcpNoDelay} property. */
    public void setTcpNoDelay(boolean enabled) {
        setProperty(PGProperty.TCP_NO_DELAY, Boolean.toString(enabled));
    }

    /** Returns the {@code unknownLength} property. */
    public int getUnknownLength() {
        return getIntProperty(PGProperty.UNKNOWN_LENGTH);
    }

    /** Sets the {@code unknownLength} property. */
    public void setUnknownLength(int unknownLength) {
        setProperty(PGProperty.UNKNOWN_LENGTH, Integer.toString(unknownLength));
    }

    private static PGProperty namedProperty(String name) throws PSQLException {
        PGProperty property = PGProperty.forName(name);
        if (property == null) {
            throw new PSQLException("Unsupported property name: " + name,
                PSQLState.INVALID_PARAMETER_VALUE);
        }
        return property;
    }

    private static String remove(Properties parsed, PGProperty property) {
        return (String) parsed.remove(property.getName());
    }
}

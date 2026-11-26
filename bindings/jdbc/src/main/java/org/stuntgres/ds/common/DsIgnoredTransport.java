package org.stuntgres.ds.common;

import org.stuntgres.PGProperty;

abstract class DsIgnoredTransport extends DsHonoured {
    private static final long serialVersionUID = 1L;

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
}

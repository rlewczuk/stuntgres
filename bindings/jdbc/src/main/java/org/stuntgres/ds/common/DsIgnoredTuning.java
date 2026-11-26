package org.stuntgres.ds.common;

import org.stuntgres.PGProperty;
import org.stuntgres.jdbc.PreferQueryMode;

abstract class DsIgnoredTuning extends DsIgnoredTransport {
    private static final long serialVersionUID = 1L;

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
}

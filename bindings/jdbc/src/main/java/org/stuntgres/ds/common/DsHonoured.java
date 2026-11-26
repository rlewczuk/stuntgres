package org.stuntgres.ds.common;

import org.stuntgres.PGProperty;
import org.stuntgres.jdbc.AutoSave;

abstract class DsHonoured extends DsStore {
    private static final long serialVersionUID = 1L;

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
}

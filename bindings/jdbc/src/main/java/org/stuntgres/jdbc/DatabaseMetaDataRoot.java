package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.RowIdLifetime;
import java.sql.SQLException;

/**
 * Rejects operations not implemented by the database metadata chain.
 * Generated from JDK 17.0.13 {@code javap java.sql.DatabaseMetaData java.sql.Wrapper}
 * output.
 */
abstract class DatabaseMetaDataRoot implements DatabaseMetaData {

    @Override
    public boolean allProceduresAreCallable() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "allProceduresAreCallable()");
    }

    @Override
    public boolean allTablesAreSelectable() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "allTablesAreSelectable()");
    }

    @Override
    public String getURL() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getURL()");
    }

    @Override
    public String getUserName() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getUserName()");
    }

    @Override
    public boolean isReadOnly() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "isReadOnly()");
    }

    @Override
    public boolean nullsAreSortedHigh() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "nullsAreSortedHigh()");
    }

    @Override
    public boolean nullsAreSortedLow() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "nullsAreSortedLow()");
    }

    @Override
    public boolean nullsAreSortedAtStart() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "nullsAreSortedAtStart()");
    }

    @Override
    public boolean nullsAreSortedAtEnd() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "nullsAreSortedAtEnd()");
    }

    @Override
    public String getDatabaseProductName() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDatabaseProductName()");
    }

    @Override
    public String getDatabaseProductVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDatabaseProductVersion()");
    }

    @Override
    public String getDriverName() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDriverName()");
    }

    @Override
    public String getDriverVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDriverVersion()");
    }

    @Override
    public int getDriverMajorVersion() {
        throw new java.lang.UnsupportedOperationException(
                "Method org.stuntgres.jdbc.PgDatabaseMetaData.getDriverMajorVersion()"
                        + " is not yet implemented.");
    }

    @Override
    public int getDriverMinorVersion() {
        throw new java.lang.UnsupportedOperationException(
                "Method org.stuntgres.jdbc.PgDatabaseMetaData.getDriverMinorVersion()"
                        + " is not yet implemented.");
    }

    @Override
    public boolean usesLocalFiles() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "usesLocalFiles()");
    }

    @Override
    public boolean usesLocalFilePerTable() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "usesLocalFilePerTable()");
    }

    @Override
    public boolean supportsMixedCaseIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsMixedCaseIdentifiers()");
    }

    @Override
    public boolean storesUpperCaseIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesUpperCaseIdentifiers()");
    }

    @Override
    public boolean storesLowerCaseIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesLowerCaseIdentifiers()");
    }

    @Override
    public boolean storesMixedCaseIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesMixedCaseIdentifiers()");
    }

    @Override
    public boolean supportsMixedCaseQuotedIdentifiers() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsMixedCaseQuotedIdentifiers()");
    }

    @Override
    public boolean storesUpperCaseQuotedIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesUpperCaseQuotedIdentifiers()");
    }

    @Override
    public boolean storesLowerCaseQuotedIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesLowerCaseQuotedIdentifiers()");
    }

    @Override
    public boolean storesMixedCaseQuotedIdentifiers() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "storesMixedCaseQuotedIdentifiers()");
    }

    @Override
    public String getIdentifierQuoteString() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getIdentifierQuoteString()");
    }

    @Override
    public String getSQLKeywords() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSQLKeywords()");
    }

    @Override
    public String getNumericFunctions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getNumericFunctions()");
    }

    @Override
    public String getStringFunctions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getStringFunctions()");
    }

    @Override
    public String getSystemFunctions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSystemFunctions()");
    }

    @Override
    public String getTimeDateFunctions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getTimeDateFunctions()");
    }

    @Override
    public String getSearchStringEscape() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSearchStringEscape()");
    }

    @Override
    public String getExtraNameCharacters() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getExtraNameCharacters()");
    }

    @Override
    public boolean supportsAlterTableWithAddColumn() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsAlterTableWithAddColumn()");
    }

    @Override
    public boolean supportsAlterTableWithDropColumn() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsAlterTableWithDropColumn()");
    }

    @Override
    public boolean supportsColumnAliasing() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsColumnAliasing()");
    }

    @Override
    public boolean nullPlusNonNullIsNull() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "nullPlusNonNullIsNull()");
    }

    @Override
    public boolean supportsConvert() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsConvert()");
    }

    @Override
    public boolean supportsConvert(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsConvert(int, int)");
    }

    @Override
    public boolean supportsTableCorrelationNames() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsTableCorrelationNames()");
    }

    @Override
    public boolean supportsDifferentTableCorrelationNames() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsDifferentTableCorrelationNames()");
    }

    @Override
    public boolean supportsExpressionsInOrderBy() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsExpressionsInOrderBy()");
    }

    @Override
    public boolean supportsOrderByUnrelated() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsOrderByUnrelated()");
    }

    @Override
    public boolean supportsGroupBy() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsGroupBy()");
    }

    @Override
    public boolean supportsGroupByUnrelated() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsGroupByUnrelated()");
    }

    @Override
    public boolean supportsGroupByBeyondSelect() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsGroupByBeyondSelect()");
    }

    @Override
    public boolean supportsLikeEscapeClause() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsLikeEscapeClause()");
    }

    @Override
    public boolean supportsMultipleResultSets() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsMultipleResultSets()");
    }

    @Override
    public boolean supportsMultipleTransactions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsMultipleTransactions()");
    }

    @Override
    public boolean supportsNonNullableColumns() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsNonNullableColumns()");
    }

    @Override
    public boolean supportsMinimumSQLGrammar() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsMinimumSQLGrammar()");
    }

    @Override
    public boolean supportsCoreSQLGrammar() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsCoreSQLGrammar()");
    }

    @Override
    public boolean supportsExtendedSQLGrammar() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsExtendedSQLGrammar()");
    }

    @Override
    public boolean supportsANSI92EntryLevelSQL() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsANSI92EntryLevelSQL()");
    }

    @Override
    public boolean supportsANSI92IntermediateSQL() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsANSI92IntermediateSQL()");
    }

    @Override
    public boolean supportsANSI92FullSQL() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsANSI92FullSQL()");
    }

    @Override
    public boolean supportsIntegrityEnhancementFacility() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsIntegrityEnhancementFacility()");
    }

    @Override
    public boolean supportsOuterJoins() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsOuterJoins()");
    }

    @Override
    public boolean supportsFullOuterJoins() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsFullOuterJoins()");
    }

    @Override
    public boolean supportsLimitedOuterJoins() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsLimitedOuterJoins()");
    }

    @Override
    public String getSchemaTerm() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSchemaTerm()");
    }

    @Override
    public String getProcedureTerm() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getProcedureTerm()");
    }

    @Override
    public String getCatalogTerm() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getCatalogTerm()");
    }

    @Override
    public boolean isCatalogAtStart() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "isCatalogAtStart()");
    }

    @Override
    public String getCatalogSeparator() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getCatalogSeparator()");
    }

    @Override
    public boolean supportsSchemasInDataManipulation() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsSchemasInDataManipulation()");
    }

    @Override
    public boolean supportsSchemasInProcedureCalls() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSchemasInProcedureCalls()");
    }

    @Override
    public boolean supportsSchemasInTableDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsSchemasInTableDefinitions()");
    }

    @Override
    public boolean supportsSchemasInIndexDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsSchemasInIndexDefinitions()");
    }

    @Override
    public boolean supportsSchemasInPrivilegeDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsSchemasInPrivilegeDefinitions()");
    }

    @Override
    public boolean supportsCatalogsInDataManipulation() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsCatalogsInDataManipulation()");
    }

    @Override
    public boolean supportsCatalogsInProcedureCalls() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsCatalogsInProcedureCalls()");
    }

    @Override
    public boolean supportsCatalogsInTableDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsCatalogsInTableDefinitions()");
    }

    @Override
    public boolean supportsCatalogsInIndexDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsCatalogsInIndexDefinitions()");
    }

    @Override
    public boolean supportsCatalogsInPrivilegeDefinitions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsCatalogsInPrivilegeDefinitions()");
    }

    @Override
    public boolean supportsPositionedDelete() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsPositionedDelete()");
    }

    @Override
    public boolean supportsPositionedUpdate() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsPositionedUpdate()");
    }

    @Override
    public boolean supportsSelectForUpdate() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSelectForUpdate()");
    }

    @Override
    public boolean supportsStoredProcedures() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsStoredProcedures()");
    }

    @Override
    public boolean supportsSubqueriesInComparisons() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSubqueriesInComparisons()");
    }

    @Override
    public boolean supportsSubqueriesInExists() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSubqueriesInExists()");
    }

    @Override
    public boolean supportsSubqueriesInIns() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSubqueriesInIns()");
    }

    @Override
    public boolean supportsSubqueriesInQuantifieds() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSubqueriesInQuantifieds()");
    }

    @Override
    public boolean supportsCorrelatedSubqueries() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsCorrelatedSubqueries()");
    }

    @Override
    public boolean supportsUnion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsUnion()");
    }

    @Override
    public boolean supportsUnionAll() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsUnionAll()");
    }

    @Override
    public boolean supportsOpenCursorsAcrossCommit() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsOpenCursorsAcrossCommit()");
    }

    @Override
    public boolean supportsOpenCursorsAcrossRollback() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsOpenCursorsAcrossRollback()");
    }

    @Override
    public boolean supportsOpenStatementsAcrossCommit() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsOpenStatementsAcrossCommit()");
    }

    @Override
    public boolean supportsOpenStatementsAcrossRollback() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsOpenStatementsAcrossRollback()");
    }

    @Override
    public int getMaxBinaryLiteralLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxBinaryLiteralLength()");
    }

    @Override
    public int getMaxCharLiteralLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxCharLiteralLength()");
    }

    @Override
    public int getMaxColumnNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnNameLength()");
    }

    @Override
    public int getMaxColumnsInGroupBy() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnsInGroupBy()");
    }

    @Override
    public int getMaxColumnsInIndex() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnsInIndex()");
    }

    @Override
    public int getMaxColumnsInOrderBy() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnsInOrderBy()");
    }

    @Override
    public int getMaxColumnsInSelect() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnsInSelect()");
    }

    @Override
    public int getMaxColumnsInTable() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxColumnsInTable()");
    }

    @Override
    public int getMaxConnections() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxConnections()");
    }

    @Override
    public int getMaxCursorNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxCursorNameLength()");
    }

    @Override
    public int getMaxIndexLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxIndexLength()");
    }

    @Override
    public int getMaxSchemaNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxSchemaNameLength()");
    }

    @Override
    public int getMaxProcedureNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxProcedureNameLength()");
    }

    @Override
    public int getMaxCatalogNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxCatalogNameLength()");
    }

    @Override
    public int getMaxRowSize() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxRowSize()");
    }

    @Override
    public boolean doesMaxRowSizeIncludeBlobs() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "doesMaxRowSizeIncludeBlobs()");
    }

    @Override
    public int getMaxStatementLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxStatementLength()");
    }

    @Override
    public int getMaxStatements() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxStatements()");
    }

    @Override
    public int getMaxTableNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxTableNameLength()");
    }

    @Override
    public int getMaxTablesInSelect() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxTablesInSelect()");
    }

    @Override
    public int getMaxUserNameLength() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getMaxUserNameLength()");
    }

    @Override
    public int getDefaultTransactionIsolation() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDefaultTransactionIsolation()");
    }

    @Override
    public boolean supportsTransactions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsTransactions()");
    }

    @Override
    public boolean supportsTransactionIsolationLevel(int arg0) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsTransactionIsolationLevel(int)");
    }

    @Override
    public boolean supportsDataDefinitionAndDataManipulationTransactions() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class,
                "supportsDataDefinitionAndDataManipulationTransactions()");
    }

    @Override
    public boolean supportsDataManipulationTransactionsOnly() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsDataManipulationTransactionsOnly()");
    }

    @Override
    public boolean dataDefinitionCausesTransactionCommit() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "dataDefinitionCausesTransactionCommit()");
    }

    @Override
    public boolean dataDefinitionIgnoredInTransactions() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "dataDefinitionIgnoredInTransactions()");
    }

    @Override
    public ResultSet getProcedures(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getProcedures(String, String, String)");
    }

    @Override
    public ResultSet getProcedureColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getProcedureColumns(String, String, String, String)");
    }

    @Override
    public ResultSet getTables(String arg0, String arg1, String arg2, String[] arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getTables(String, String, String, String[])");
    }

    @Override
    public ResultSet getSchemas() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSchemas()");
    }

    @Override
    public ResultSet getCatalogs() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getCatalogs()");
    }

    @Override
    public ResultSet getTableTypes() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getTableTypes()");
    }

    @Override
    public ResultSet getColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getColumns(String, String, String, String)");
    }

    @Override
    public ResultSet getColumnPrivileges(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getColumnPrivileges(String, String, String, String)");
    }

    @Override
    public ResultSet getTablePrivileges(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getTablePrivileges(String, String, String)");
    }

    @Override
    public ResultSet getBestRowIdentifier(
            String arg0,
            String arg1,
            String arg2,
            int arg3,
            boolean arg4) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class,
                "getBestRowIdentifier(String, String, String, int, boolean)");
    }

    @Override
    public ResultSet getVersionColumns(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getVersionColumns(String, String, String)");
    }

    @Override
    public ResultSet getPrimaryKeys(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getPrimaryKeys(String, String, String)");
    }

    @Override
    public ResultSet getImportedKeys(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getImportedKeys(String, String, String)");
    }

    @Override
    public ResultSet getExportedKeys(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getExportedKeys(String, String, String)");
    }

    @Override
    public ResultSet getCrossReference(
            String arg0,
            String arg1,
            String arg2,
            String arg3,
            String arg4,
            String arg5) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class,
                "getCrossReference(String, String, String, String, String, String)");
    }

    @Override
    public ResultSet getTypeInfo() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getTypeInfo()");
    }

    @Override
    public ResultSet getIndexInfo(String arg0, String arg1, String arg2, boolean arg3, boolean arg4)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getIndexInfo(String, String, String, boolean, boolean)");
    }

    @Override
    public boolean supportsResultSetType(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsResultSetType(int)");
    }

    @Override
    public boolean supportsResultSetConcurrency(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsResultSetConcurrency(int, int)");
    }

    @Override
    public boolean ownUpdatesAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "ownUpdatesAreVisible(int)");
    }

    @Override
    public boolean ownDeletesAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "ownDeletesAreVisible(int)");
    }

    @Override
    public boolean ownInsertsAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "ownInsertsAreVisible(int)");
    }

    @Override
    public boolean othersUpdatesAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "othersUpdatesAreVisible(int)");
    }

    @Override
    public boolean othersDeletesAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "othersDeletesAreVisible(int)");
    }

    @Override
    public boolean othersInsertsAreVisible(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "othersInsertsAreVisible(int)");
    }

    @Override
    public boolean updatesAreDetected(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "updatesAreDetected(int)");
    }

    @Override
    public boolean deletesAreDetected(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "deletesAreDetected(int)");
    }

    @Override
    public boolean insertsAreDetected(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "insertsAreDetected(int)");
    }

    @Override
    public boolean supportsBatchUpdates() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsBatchUpdates()");
    }

    @Override
    public ResultSet getUDTs(String arg0, String arg1, String arg2, int[] arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getUDTs(String, String, String, int[])");
    }

    @Override
    public Connection getConnection() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getConnection()");
    }

    @Override
    public boolean supportsSavepoints() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsSavepoints()");
    }

    @Override
    public boolean supportsNamedParameters() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsNamedParameters()");
    }

    @Override
    public boolean supportsMultipleOpenResults() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsMultipleOpenResults()");
    }

    @Override
    public boolean supportsGetGeneratedKeys() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsGetGeneratedKeys()");
    }

    @Override
    public ResultSet getSuperTypes(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTypes(String, String, String)");
    }

    @Override
    public ResultSet getSuperTables(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTables(String, String, String)");
    }

    @Override
    public ResultSet getAttributes(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getAttributes(String, String, String, String)");
    }

    @Override
    public boolean supportsResultSetHoldability(int arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsResultSetHoldability(int)");
    }

    @Override
    public int getResultSetHoldability() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getResultSetHoldability()");
    }

    @Override
    public int getDatabaseMajorVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDatabaseMajorVersion()");
    }

    @Override
    public int getDatabaseMinorVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getDatabaseMinorVersion()");
    }

    @Override
    public int getJDBCMajorVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getJDBCMajorVersion()");
    }

    @Override
    public int getJDBCMinorVersion() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getJDBCMinorVersion()");
    }

    @Override
    public int getSQLStateType() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSQLStateType()");
    }

    @Override
    public boolean locatorsUpdateCopy() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "locatorsUpdateCopy()");
    }

    @Override
    public boolean supportsStatementPooling() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsStatementPooling()");
    }

    @Override
    public RowIdLifetime getRowIdLifetime() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getRowIdLifetime()");
    }

    @Override
    public ResultSet getSchemas(String arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getSchemas(String, String)");
    }

    @Override
    public boolean supportsStoredFunctionsUsingCallSyntax() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "supportsStoredFunctionsUsingCallSyntax()");
    }

    @Override
    public boolean autoCommitFailureClosesAllResultSets() throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "autoCommitFailureClosesAllResultSets()");
    }

    @Override
    public ResultSet getClientInfoProperties() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getClientInfoProperties()");
    }

    @Override
    public ResultSet getFunctions(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getFunctions(String, String, String)");
    }

    @Override
    public ResultSet getFunctionColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getFunctionColumns(String, String, String, String)");
    }

    @Override
    public ResultSet getPseudoColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getPseudoColumns(String, String, String, String)");
    }

    @Override
    public boolean generatedKeyAlwaysReturned() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "generatedKeyAlwaysReturned()");
    }

    @Override
    public boolean supportsRefCursors() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "supportsRefCursors()");
    }

    @Override
    public <T> T unwrap(Class<T> arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "unwrap(Class)");
    }

    @Override
    public boolean isWrapperFor(Class<?> arg0) throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "isWrapperFor(Class)");
    }
}

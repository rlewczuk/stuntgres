package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Types;
import org.stuntgres.core.BasicSetters;
import org.stuntgres.core.Oid;
import org.stuntgres.core.ParamValue;

/** SQLXML parameters (design 6.3). */
abstract class PsXml extends PsLobs {
    PsXml(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setSQLXML(int parameterIndex, SQLXML xmlObject) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            bind(parameterIndex, sqlXml(xmlObject));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setObject(int parameterIndex, Object x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof PgSQLXML xml) {
                bind(parameterIndex, sqlXml(xml));
            } else {
                super.setObject(parameterIndex, x);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType) throws SQLException {
        setObject(parameterIndex, x, targetSqlType, -1);
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType, int scale)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof PgSQLXML xml) {
                bind(parameterIndex, sqlXml(xml));
            } else {
                super.setObject(parameterIndex, x, targetSqlType, scale);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    private ParamValue sqlXml(SQLXML xmlObject) throws SQLException {
        if (xmlObject == null) {
            return BasicSetters.setNull(Types.SQLXML, context());
        }
        String text = xmlObject instanceof PgSQLXML xml ? xml.text() : xmlObject.getString();
        if (text == null) {
            return BasicSetters.setNull(Types.SQLXML, context());
        }
        return new ParamValue(Oid.XML, text);
    }
}
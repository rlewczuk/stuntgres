package org.stuntgres.ds;

import java.lang.reflect.InvocationHandler;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Statement;
import org.stuntgres.PGStatement;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The invocation handler behind a statement handle of a pooled connection. It answers
 * {@code isClosed} and {@code close} here, returns the connection handle from
 * {@code getConnection} and forwards every other call to the physical statement, reporting
 * fatal errors to the listeners of the owning pooled connection (JDBC-FEATURES 9.1). The
 * expected behavior was recorded with pgjdbc 42.7.13 in {@code probe/pgjdbc-probe.txt}.
 */
final class StatementHandle implements InvocationHandler {
    private final ConnectionHandle handle;
    private final Connection proxyConnection;
    private final Statement physical;

    /**
     * Creates a handler for one physical statement.
     *
     * @param handle the connection handle that created the statement
     * @param proxyConnection the connection proxy that created the statement
     * @param physical the physical statement that receives forwarded calls
     */
    private StatementHandle(ConnectionHandle handle, Connection proxyConnection,
            Statement physical) {
        this.handle = handle;
        this.proxyConnection = proxyConnection;
        this.physical = physical;
    }

    /**
     * Wraps a physical statement in a proxy that implements its JDBC interface and
     * {@link PGStatement}, so callers only see a statement handle.
     *
     * @param handle the connection handle that created the statement
     * @param proxy the connection proxy that created the statement
     * @param statement the physical statement to forward calls to
     * @return the statement handle
     */
    static Statement wrap(ConnectionHandle handle, Connection proxy, Statement statement) {
        Class<?>[] interfaces;
        if (statement instanceof CallableStatement) {
            interfaces = new Class<?>[] {CallableStatement.class, PGStatement.class};
        } else if (statement instanceof PreparedStatement) {
            interfaces = new Class<?>[] {PreparedStatement.class, PGStatement.class};
        } else {
            interfaces = new Class<?>[] {Statement.class, PGStatement.class};
        }
        return (Statement) Proxy.newProxyInstance(StatementHandle.class.getClassLoader(),
                interfaces, new StatementHandle(handle, proxy, statement));
    }

    /** {@inheritDoc} */
    @Override
    public Object invoke(Object proxy, Method method, Object[] args) throws Throwable {
        String name = method.getName();
        if (method.getDeclaringClass() == Object.class) {
            if (name.equals("toString")) {
                return "Pooled statement wrapping physical statement " + physical;
            }
            if (name.equals("equals")) {
                return proxy == args[0];
            }
            if (name.equals("hashCode")) {
                return System.identityHashCode(proxy);
            }
        }
        try {
            if (name.equals("isClosed")) {
                return physical.isClosed();
            }
            if (name.equals("close")) {
                physical.close();
                return null;
            }
            if (physical.isClosed()) {
                throw new PSQLException("This statement has been closed.",
                        PSQLState.OBJECT_NOT_IN_STATE);
            }
            if (name.equals("getConnection")) {
                return proxyConnection.isClosed() ? null : proxyConnection;
            }
            return method.invoke(physical, args);
        } catch (InvocationTargetException e) {
            Throwable target = e.getTargetException();
            if (target instanceof SQLException sqlException) {
                handle.fireError(sqlException);
            }
            throw target;
        } catch (SQLException e) {
            handle.fireError(e);
            throw e;
        }
    }
}
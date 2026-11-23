package org.stuntgres.testing;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Reference and oracle mode: the PostgreSQL container that tools/oracle_container.sh
 * started. A test class gets a database of its own, created and dropped through an
 * administrative pgjdbc connection.
 */
final class ContainerBackend implements Backend {
    private final Mode mode = Mode.current();
    private final String host = Props.require("stuntgres.test.host");
    private final int port = Integer.parseInt(Props.require("stuntgres.test.port"));
    private final String user = Props.require("stuntgres.test.user");
    private final String password = Props.require("stuntgres.test.password");
    private final AtomicInteger counter = new AtomicInteger();
    private Connection admin;

    ContainerBackend() {
    }

    private synchronized Statement statement() throws SQLException {
        if (admin == null) {
            admin = DriverManager.getConnection("jdbc:postgresql://" + host + ":" + port + "/"
                + Props.require("stuntgres.test.database"), user, password);
        }
        return admin.createStatement();
    }

    @Override
    public synchronized TestDatabase acquire() throws SQLException {
        String name = String.format("t%05d", counter.incrementAndGet());
        try (Statement statement = statement()) {
            statement.execute("CREATE DATABASE \"" + name + "\"");
        }
        return new TestDatabase(mode, host, port, name, user, password);
    }

    @Override
    public synchronized void release(TestDatabase database) throws SQLException {
        try (Statement statement = statement()) {
            statement.execute("DROP DATABASE \"" + database.name() + "\" WITH (FORCE)");
        }
    }

    @Override
    public synchronized void close() {
        if (admin != null) {
            try {
                admin.close();
            } catch (SQLException e) {
                // The container is removed by the script anyway.
            }
            admin = null;
        }
    }
}

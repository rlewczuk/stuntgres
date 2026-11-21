package org.stuntgres.testing;

import org.junit.jupiter.api.extension.BeforeAllCallback;
import org.junit.jupiter.api.extension.ExtensionContext;
import org.junit.jupiter.api.extension.ExtensionContext.Namespace;
import org.junit.jupiter.api.extension.ExtensionContext.Store;
import org.junit.jupiter.api.extension.ParameterContext;
import org.junit.jupiter.api.extension.ParameterResolver;

/**
 * Gives a {@link DatabaseTest} class its {@link TestDatabase}: acquired from the
 * backend of the mode before the first test of the class, released after the last.
 */
public final class DatabaseExtension implements BeforeAllCallback, ParameterResolver {
    private static final Namespace NAMESPACE = Namespace.create(DatabaseExtension.class);

    /** The backend of the run; closed by JUnit when the whole run ends. */
    private static final class BackendHolder implements Store.CloseableResource {
        private final Backend backend;

        BackendHolder(Backend backend) {
            this.backend = backend;
        }

        @Override
        public void close() {
            backend.close();
        }
    }

    /** The database of one class; released by JUnit when the class ends. */
    private static final class Lease implements Store.CloseableResource {
        private final Backend backend;
        private final TestDatabase database;

        Lease(Backend backend, TestDatabase database) {
            this.backend = backend;
            this.database = database;
        }

        @Override
        public void close() throws Exception {
            backend.release(database);
        }
    }

    /** Created by JUnit. */
    public DatabaseExtension() {
    }

    /** The backend class of a mode; loaded by name because each belongs to its own part. */
    private static Backend create(Mode mode) {
        String name;
        switch (mode) {
            case REFERENCE:
            case ORACLE:
                name = "ContainerBackend";
                break;
            case SERVER:
                name = "ServerBackend";
                break;
            case NATIVE:
                name = "NativeBackend";
                break;
            default:
                throw new IllegalStateException("a @DatabaseTest class cannot run in " + mode
                    + " mode");
        }
        try {
            return (Backend) Class.forName("org.stuntgres.testing." + name)
                .getDeclaredConstructor().newInstance();
        } catch (ReflectiveOperationException e) {
            throw new IllegalStateException(mode + " mode is not available yet: class " + name
                + " is missing or cannot be created", e);
        }
    }

    private static Backend backend(ExtensionContext context) {
        return context.getRoot().getStore(NAMESPACE)
            .getOrComputeIfAbsent("backend", key -> new BackendHolder(create(Mode.current())),
                BackendHolder.class).backend;
    }

    private static TestDatabase database(ExtensionContext context) {
        Backend backend = backend(context);
        return context.getStore(NAMESPACE).getOrComputeIfAbsent("database", key -> {
            try {
                return new Lease(backend, backend.acquire());
            } catch (Exception e) {
                throw new IllegalStateException("cannot create the test database", e);
            }
        }, Lease.class).database;
    }

    @Override
    public void beforeAll(ExtensionContext context) {
        database(context);
    }

    @Override
    public boolean supportsParameter(ParameterContext parameter, ExtensionContext context) {
        return parameter.getParameter().getType() == TestDatabase.class;
    }

    @Override
    public Object resolveParameter(ParameterContext parameter, ExtensionContext context) {
        return database(context);
    }
}

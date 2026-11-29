package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.SQLXML;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.xml.DefaultPGXmlFactoryFactory;
import org.stuntgres.xml.LegacyInsecurePGXmlFactoryFactory;
import org.stuntgres.xml.PGXmlFactoryFactory;

/** Owns SQLXML creation and XML factory resolution for a connection; XML-01-FACTORY. */
abstract class ConnXml extends ConnLobs {
    private static final String LEGACY_INSECURE = "LEGACY_INSECURE";

    // Resolved lazily and cached; a race may resolve twice and keep an equivalent instance.
    private volatile PGXmlFactoryFactory resolvedXmlFactoryFactory;

    ConnXml(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public SQLXML createSQLXML() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return new PgSQLXML(this);
        } finally {
            lock.unlock();
        }
    }

    /**
     * Returns the XML factory selected by the {@code xmlFactoryFactory} property.
     *
     * <p>No connection lock is taken: resolution never reaches the session or the pq layer,
     * touches no connection state except this cache, and a duplicate resolution caused by a
     * race produces an equivalent factory.
     *
     * @return the resolved XML factory
     * @throws SQLException when the configured class cannot be loaded or instantiated
     */
    final PGXmlFactoryFactory xmlFactoryFactory() throws SQLException {
        PGXmlFactoryFactory resolved = resolvedXmlFactoryFactory;
        if (resolved != null) {
            return resolved;
        }
        String name = PGProperty.XML_FACTORY_FACTORY.getOrDefault(info);
        PGXmlFactoryFactory factory;
        if (name.isEmpty()) {
            factory = DefaultPGXmlFactoryFactory.INSTANCE;
        } else if (LEGACY_INSECURE.equals(name)) {
            factory = LegacyInsecurePGXmlFactoryFactory.INSTANCE;
        } else {
            factory = instantiate(name);
        }
        resolvedXmlFactoryFactory = factory;
        return factory;
    }

    private static PGXmlFactoryFactory instantiate(String name) throws SQLException {
        try {
            Class<?> type;
            try {
                type = Class.forName(name, false, ConnXml.class.getClassLoader());
            } catch (ClassNotFoundException driverMissing) {
                type = Class.forName(name, false,
                        Thread.currentThread().getContextClassLoader());
            }
            return type.asSubclass(PGXmlFactoryFactory.class).getConstructor().newInstance();
        } catch (ReflectiveOperationException | ClassCastException | LinkageError failure) {
            throw Errors.invalidValue("xmlFactoryFactory", name);
        }
    }
}
package org.stuntgres.testing;

/** System properties the mode scripts pass to the test JVM. */
final class Props {
    private Props() {
    }

    /**
     * Returns a property the mode script must have set.
     *
     * @param name the property name
     * @return its value
     */
    static String require(String name) {
        String value = System.getProperty(name);
        if (value == null || value.isEmpty()) {
            throw new IllegalStateException("system property " + name + " is not set; run the"
                + " tests with make -C bindings/jdbc check MODE=<mode>");
        }
        return value;
    }
}

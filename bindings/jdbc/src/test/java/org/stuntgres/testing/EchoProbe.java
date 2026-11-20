package org.stuntgres.testing;

/** A child JVM probe for properties, arguments, output and process identity. */
public final class EchoProbe {
    private EchoProbe() {
    }

    /**
     * Prints the supplied property and arguments, then exits with status 3.
     *
     * @param arguments values to echo; {@code pid} requests this process's PID
     */
    public static void main(String[] arguments) {
        System.out.println("prop=" + System.getProperty("echo.value"));
        for (String argument : arguments) {
            if ("pid".equals(argument)) {
                System.out.println(ProcessHandle.current().pid());
            } else {
                System.out.println(argument);
            }
        }
        System.err.println("err");
        System.exit(3);
    }
}

package org.stuntgres.testing;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/**
 * Runs a main class in a fresh JVM. Tests of code that keeps state for the whole
 * process (the native loader) use it, because the test JVM is shared by all tests.
 */
public final class ChildJvm {
    /** What a child JVM left behind. */
    public static final class Outcome {
        private final int exitCode;
        private final String output;

        Outcome(int exitCode, String output) {
            this.exitCode = exitCode;
            this.output = output;
        }

        /**
         * Returns the exit code.
         *
         * @return the exit code of the JVM
         */
        public int exitCode() {
            return exitCode;
        }

        /**
         * Returns standard output and standard error, in the order written.
         *
         * @return the text
         */
        public String output() {
            return output;
        }
    }

    private ChildJvm() {
    }

    /**
     * Runs {@code mainClass} with the class path of the test JVM.
     *
     * @param mainClass the class with the main method
     * @param properties system properties of the child
     * @param extraClassPath directories or jars put in front of the class path
     * @param arguments program arguments
     * @return exit code and output
     * @throws IOException when the JVM cannot be started or does not end in 60 s
     */
    public static Outcome run(Class<?> mainClass, Map<String, String> properties,
            List<String> extraClassPath, String... arguments) throws IOException {
        List<String> command = new ArrayList<>();
        command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
        command.add("--enable-native-access=ALL-UNNAMED");
        command.add("-Xcheck:jni");
        StringBuilder classPath = new StringBuilder();
        for (String entry : extraClassPath) {
            classPath.append(entry).append(':');
        }
        classPath.append(System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path")));
        command.add("-cp");
        command.add(classPath.toString());
        for (Map.Entry<String, String> property : properties.entrySet()) {
            command.add("-D" + property.getKey() + "=" + property.getValue());
        }
        command.add(mainClass.getName());
        for (String argument : arguments) {
            command.add(argument);
        }
        Path output = Files.createTempFile("stuntgres-child-", ".out");
        try {
            ProcessBuilder builder = new ProcessBuilder(command);
            builder.redirectErrorStream(true);
            builder.redirectOutput(output.toFile());
            Process process = builder.start();
            try {
                if (!process.waitFor(60, TimeUnit.SECONDS)) {
                    process.destroyForcibly();
                    throw new IOException("the child JVM did not end in 60 s");
                }
            } catch (InterruptedException e) {
                process.destroyForcibly();
                Thread.currentThread().interrupt();
                throw new IOException("interrupted while waiting for the child JVM", e);
            }
            return new Outcome(process.exitValue(),
                new String(Files.readAllBytes(output), StandardCharsets.UTF_8));
        } finally {
            Files.deleteIfExists(output);
        }
    }
}

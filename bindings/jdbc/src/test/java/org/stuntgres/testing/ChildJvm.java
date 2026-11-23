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

    /** Single-invocation ownership, including failures after a successful start. */
    static class Completion {
        private final long timeout;
        private final TimeUnit unit;
        private Path output;
        private Process process;
        private boolean observed;
        private boolean interrupted;
        private boolean cleaned;
        private List<Throwable> failures;

        Completion(long timeout, TimeUnit unit) {
            this.timeout = timeout;
            this.unit = unit;
        }

        void started(Process child, Path capture) throws IOException {
        }

        void terminate(Process child) {
            child.destroyForcibly();
        }

        int await(Process child) throws InterruptedException {
            return child.waitFor();
        }

        void deleteOutput(Path capture) throws IOException {
            Files.deleteIfExists(capture);
        }

        final Throwable cleanup(Throwable primary) {
            interrupted |= Thread.interrupted();
            try {
                if (!cleaned) {
                    if (process != null && !observed) {
                        retire();
                    }
                    if (process == null || observed) {
                        cleaned = true;
                        if (output != null) {
                            try {
                                deleteOutput(output);
                            } catch (IOException | RuntimeException | Error failure) {
                                remember(failure);
                            }
                        }
                    }
                }
                return result(primary);
            } finally {
                interrupted |= Thread.interrupted();
                if (interrupted) {
                    Thread.currentThread().interrupt();
                }
            }
        }

        private void retire() {
            try {
                if (process.isAlive()) {
                    terminate(process);
                }
            } catch (RuntimeException | Error failure) {
                remember(failure);
                try {
                    process.destroyForcibly();
                } catch (RuntimeException | Error fallback) {
                    remember(fallback);
                    confirmAfterFailedTermination();
                    return;
                }
            }
            boolean direct = false;
            for (;;) {
                interrupted |= Thread.interrupted();
                try {
                    if (direct) {
                        process.waitFor();
                    } else {
                        await(process);
                    }
                    if (!process.isAlive()) {
                        observed = true;
                        return;
                    }
                    remember(new IOException("waiting did not confirm child JVM completion"));
                    if (direct) {
                        unconfirmed();
                        return;
                    }
                    direct = true;
                    process.destroyForcibly();
                } catch (InterruptedException failure) {
                    interrupted = true;
                    remember(failure);
                } catch (RuntimeException | Error failure) {
                    remember(failure);
                    if (direct) {
                        unconfirmed();
                        return;
                    }
                    direct = true;
                }
            }
        }

        private void confirmAfterFailedTermination() {
            for (;;) {
                interrupted |= Thread.interrupted();
                try {
                    // A failed termination request cannot justify an unbounded live wait.
                    observed = process.waitFor(0, TimeUnit.NANOSECONDS) && !process.isAlive();
                    break;
                } catch (InterruptedException failure) {
                    interrupted = true;
                    remember(failure);
                } catch (RuntimeException | Error failure) {
                    remember(failure);
                    break;
                }
            }
            if (!observed) {
                unconfirmed();
            }
        }

        private void unconfirmed() {
            remember(new IOException("child JVM completion is unconfirmed; capture retained"));
        }

        private void remember(Throwable failure) {
            if (failures == null) {
                failures = new ArrayList<>();
            }
            for (Throwable previous : failures) {
                if (previous == failure) {
                    return;
                }
            }
            failures.add(failure);
        }

        private Throwable result(Throwable primary) {
            Throwable result = primary;
            if (failures != null) {
                for (Throwable failure : failures) {
                    if (result == null) {
                        result = failure;
                    } else if (result != failure && !containsSuppressed(result, failure)) {
                        result.addSuppressed(failure);
                    }
                }
            }
            return result;
        }

        private static boolean containsSuppressed(Throwable primary, Throwable failure) {
            for (Throwable suppressed : primary.getSuppressed()) {
                if (suppressed == failure) {
                    return true;
                }
            }
            return false;
        }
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
        return run(mainClass, properties, extraClassPath,
            new Completion(60, TimeUnit.SECONDS), arguments);
    }

    static Outcome run(Class<?> mainClass, Map<String, String> properties,
            List<String> extraClassPath, Completion completion, String... arguments)
            throws IOException {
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
        completion.output = output;
        Throwable primary = null;
        try {
            ProcessBuilder builder = new ProcessBuilder(command);
            builder.redirectErrorStream(true);
            builder.redirectOutput(output.toFile());
            Process process = builder.start();
            completion.process = process;
            completion.started(process, output);
            try {
                if (!process.waitFor(completion.timeout, completion.unit)) {
                    throw new IOException("the child JVM did not end in 60 s");
                }
                completion.observed = true;
            } catch (InterruptedException e) {
                completion.interrupted = true;
                throw new IOException("interrupted while waiting for the child JVM", e);
            }
            return new Outcome(process.exitValue(),
                new String(Files.readAllBytes(output), StandardCharsets.UTF_8));
        } catch (IOException | RuntimeException | Error failure) {
            primary = failure;
            throw failure;
        } finally {
            Throwable failure = completion.cleanup(primary);
            if (primary == null && failure != null) {
                if (failure instanceof IOException checked) {
                    throw checked;
                }
                if (failure instanceof RuntimeException unchecked) {
                    throw unchecked;
                }
                if (failure instanceof Error error) {
                    throw error;
                }
                throw new IOException("could not complete child JVM cleanup", failure);
            }
        }
    }
}

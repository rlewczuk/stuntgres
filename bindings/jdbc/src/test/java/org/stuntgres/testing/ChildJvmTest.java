package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;

@UnitTest
class ChildJvmTest {
    @Test
    void runsAMainClassInAFreshJvm() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(EchoProbe.class, Map.of("echo.value", "v1"),
            List.of(), "a", "b c");
        assertEquals(3, outcome.exitCode());
        assertEquals("prop=v1\na\nb c\nerr\n", outcome.output());
    }

    @Test
    void childIsAnotherProcess() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(EchoProbe.class, Map.of(), List.of(), "pid");
        long childPid = Long.parseLong(outcome.output().split("\n")[1]);
        assertNotEquals(ProcessHandle.current().pid(), childPid);
    }

    private static final long BOUND_MILLIS = 10_000;
    private static final String FIXTURE = "owned-child-fixture";

    @Test
    void ordinaryZeroExitUsesThePublicLauncher() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(ZeroProbe.class, Map.of(), List.of());
        assertEquals(0, outcome.exitCode());
        assertEquals("", outcome.output());
    }

    @Test
    void realTimedWaitReapsBeforeFixtureAndOutputRelease() throws Exception {
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 1, TimeUnit.MILLISECONDS);
            Invocation invocation = invoke(completion, worker -> { });
            assertTrue(invocation.failure instanceof IOException);
            assertEquals("the child JVM did not end in 60 s", invocation.failure.getMessage());
            assertNull(invocation.failure.getCause());
            assertFalse(invocation.interrupted);
            assertRemoved(child);
            assertRecovery();
        }
    }

    @Test
    void realTimedWaitInterruptionReapsAndRestoresInterrupt() throws Exception {
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS);
            Invocation invocation = invoke(completion, worker -> {
                await(child.ready, "child readiness");
                awaitTimedWait(worker);
                worker.interrupt();
            });
            assertTrue(invocation.failure instanceof IOException);
            assertEquals("interrupted while waiting for the child JVM",
                invocation.failure.getMessage());
            assertTrue(invocation.failure.getCause() instanceof InterruptedException);
            assertTrue(invocation.interrupted);
            assertRemoved(child);
            assertRecovery();
        }
    }

    @Test
    void repeatedCleanupInterruptionsKeepThePrimaryAndCompleteTheWait() throws Exception {
        IOException primary = new IOException("post-start primary");
        CountDownLatch[] gates = {new CountDownLatch(1), new CountDownLatch(1)};
        List<InterruptedException> interruptions = new ArrayList<>();
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS) {
                private int attempt;

                @Override
                void started(Process process, Path output) throws IOException {
                    super.started(process, output);
                    throw primary;
                }

                @Override
                int await(Process process) throws InterruptedException {
                    if (attempt < gates.length) {
                        int gate = attempt++;
                        gates[gate].countDown();
                        try {
                            assertTrue(new CountDownLatch(1).await(BOUND_MILLIS,
                                TimeUnit.MILLISECONDS), "cleanup gate must be interrupted");
                        } catch (InterruptedException interrupted) {
                            interruptions.add(interrupted);
                            throw interrupted;
                        }
                    }
                    return super.await(process);
                }
            };
            Invocation invocation = invoke(completion, worker -> {
                for (CountDownLatch gate : gates) {
                    await(gate, "cleanup wait gate");
                    awaitTimedWait(worker);
                    worker.interrupt();
                }
            });
            assertSame(primary, invocation.failure);
            assertEquals(2, interruptions.size());
            assertArrayEquals(interruptions.toArray(), primary.getSuppressed());
            assertTrue(invocation.interrupted);
            assertRemoved(child);
            assertRecovery();
        }
    }

    @Test
    void postStartCheckedUncheckedAndErrorPrimariesKeepTheirIdentity() throws Exception {
        for (Throwable primary : List.of(new IOException("checked primary"),
                new IllegalStateException("unchecked primary"),
                new AssertionError("error primary"))) {
            try (HeldChild child = new HeldChild()) {
                Observed completion = failingAfterStart(child, primary);
                Invocation invocation = invoke(completion, worker -> { });
                assertSame(primary, invocation.failure);
                assertEquals(0, primary.getSuppressed().length);
                assertRemoved(child);
                assertRecovery();
            }
        }
    }

    @Test
    void processFailuresDoNotPreventReapingOrSuppressOutputFailure() throws Exception {
        IOException primary = new IOException("primary");
        SecurityException termination = new SecurityException("termination denied");
        IllegalStateException waiting = new IllegalStateException("wait failed");
        IOException deletion = new IOException("output deletion failed");
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS) {
                @Override
                void started(Process process, Path output) throws IOException {
                    super.started(process, output);
                    throw primary;
                }

                @Override
                void terminate(Process process) {
                    assertSame(child.process, process);
                    assertTrue(child.handle.isAlive());
                    throw termination;
                }

                @Override
                int await(Process process) {
                    assertSame(child.process, process);
                    throw waiting;
                }

                @Override
                void deleteOutput(Path output) throws IOException {
                    observeOutputRetirement(output);
                    throw deletion;
                }
            };
            completion.cleanupWaitRequired = false;
            Invocation invocation = invoke(completion, worker -> { });
            assertSame(primary, invocation.failure);
            assertArrayEquals(new Throwable[] {termination, waiting, deletion},
                primary.getSuppressed());
            assertTrue(completion.directWaitObserved);
            assertTrue(Files.exists(child.output));
            assertFalse(Files.exists(child.fixture));
            assertRecovery();
        }
    }

    @Test
    void outputDeletionFailureOnNormalCompletionIsTheFailure() throws Exception {
        IOException deletion = new IOException("normal output deletion failed");
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS) {
                @Override
                void started(Process process, Path output) throws IOException {
                    super.started(process, output);
                    child.release();
                }

                @Override
                void deleteOutput(Path output) throws IOException {
                    observeOutputRetirement(output);
                    throw deletion;
                }
            };
            completion.cleanupWaitRequired = false;
            Invocation invocation = invoke(completion, worker -> { });
            assertSame(deletion, invocation.failure);
            assertNull(invocation.outcome);
            assertEquals(0, deletion.getSuppressed().length);
            assertTrue(Files.exists(child.output));
            assertRecovery();
        }
    }

    @Test
    void outputDeletionFailureIsSuppressedOntoPostStartPrimary() throws Exception {
        IOException primary = new IOException("post-start primary");
        IOException deletion = new IOException("output deletion failed");
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS) {
                @Override
                void started(Process process, Path output) throws IOException {
                    super.started(process, output);
                    throw primary;
                }

                @Override
                void deleteOutput(Path output) throws IOException {
                    observeOutputRetirement(output);
                    throw deletion;
                }
            };
            Invocation invocation = invoke(completion, worker -> { });
            assertSame(primary, invocation.failure);
            assertArrayEquals(new Throwable[] {deletion}, primary.getSuppressed());
            assertTrue(Files.exists(child.output));
            assertRecovery();
        }
    }

    @Test
    void invalidNulCommandCleansCaptureWithoutOwningAChild() throws IOException {
        try (StartupCompletion completion = new StartupCompletion(null)) {
            IOException primary = assertThrows(IOException.class, () ->
                ChildJvm.run(ZeroProbe.class, Map.of("invalid", "\0"), List.of(), completion));
            assertNotNull(completion.output);
            assertFalse(completion.started);
            assertFalse(Files.exists(completion.output));
            assertEquals(0, primary.getSuppressed().length);
            completion.finished = true;
            assertSame(primary, completion.cleanup(primary));
            assertSame(primary, completion.cleanup(primary));
            assertFalse(Files.exists(completion.output));
            assertRecovery();
        }
    }

    @Test
    void startupFailureKeepsPrimaryWhenCaptureDeletionFails() throws IOException {
        IOException deletion = new IOException("startup output deletion failed");
        try (StartupCompletion completion = new StartupCompletion(deletion)) {
            IOException primary = assertThrows(IOException.class, () ->
                ChildJvm.run(ZeroProbe.class, Map.of("invalid", "\0"), List.of(), completion));
            assertFalse(completion.started);
            assertNotNull(completion.output);
            assertTrue(Files.exists(completion.output));
            assertArrayEquals(new Throwable[] {deletion}, primary.getSuppressed());
            assertRecovery();
        }
    }

    @Test
    void alreadyExitedChildIsAwaitedAndSuccessfulCleanupIsIdempotent() throws Exception {
        IOException primary = new IOException("already exited primary");
        try (HeldChild child = new HeldChild()) {
            Observed completion = new Observed(child, 60, TimeUnit.SECONDS) {
                @Override
                void started(Process process, Path output) throws IOException {
                    super.started(process, output);
                    child.release();
                    try {
                        assertTrue(process.waitFor(BOUND_MILLIS, TimeUnit.MILLISECONDS));
                    } catch (InterruptedException interrupted) {
                        Thread.currentThread().interrupt();
                        throw new IOException("interrupted preparing exited child", interrupted);
                    }
                    assertEquals(0, process.exitValue());
                    throw primary;
                }
            };
            Invocation invocation = invoke(completion, worker -> { });
            assertSame(primary, invocation.failure);
            assertRemoved(child);
            completion.finished = true;
            assertSame(primary, completion.cleanup(primary));
            assertSame(primary, completion.cleanup(primary));
            assertEquals(0, primary.getSuppressed().length);
            assertRemoved(child);
            assertRecovery();
        }
    }

    private static Observed failingAfterStart(HeldChild child, Throwable primary) {
        return new Observed(child, 60, TimeUnit.SECONDS) {
            @Override
            void started(Process process, Path output) throws IOException {
                super.started(process, output);
                if (primary instanceof IOException checked) {
                    throw checked;
                }
                if (primary instanceof RuntimeException unchecked) {
                    throw unchecked;
                }
                throw (Error) primary;
            }
        };
    }

    private static Invocation invoke(Observed completion, Consumer<Thread> control)
            throws IOException, InterruptedException {
        try (Invocation invocation = new Invocation(completion)) {
            invocation.worker.start();
            control.accept(invocation.worker);
            try {
                invocation.worker.join(BOUND_MILLIS);
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                throw interrupted;
            }
            assertFalse(invocation.worker.isAlive(), "invoking worker did not finish");
            if (invocation.boundaryFailure != null) {
                throw new AssertionError("unsafe fixture release at invoking boundary",
                    invocation.boundaryFailure);
            }
            return invocation;
        }
    }

    private static void await(CountDownLatch latch, String what) {
        try {
            assertTrue(latch.await(BOUND_MILLIS, TimeUnit.MILLISECONDS), what);
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
            throw new AssertionError("interrupted waiting for " + what, interrupted);
        }
    }

    private static void awaitTimedWait(Thread worker) {
        Waits.until(BOUND_MILLIS, "worker's actual timed wait",
            () -> worker.getState() == Thread.State.TIMED_WAITING);
    }

    private static void assertRemoved(HeldChild child) {
        assertNotNull(child.process);
        assertFalse(child.process.isAlive());
        assertFalse(child.handle.isAlive());
        assertFalse(Files.exists(child.fixture));
        assertFalse(Files.exists(child.output));
    }

    private static void assertRecovery() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(EchoProbe.class, Map.of("echo.value", "v1"),
            List.of(), "a", "b c");
        assertEquals(3, outcome.exitCode());
        assertEquals("prop=v1\na\nb c\nerr\n", outcome.output());
    }

    private static class Observed extends ChildJvm.Completion {
        final HeldChild child;
        boolean cleanupWaitRequired = true;
        boolean waitObserved;
        boolean directWaitObserved;
        boolean outputObserved;
        boolean finished;

        Observed(HeldChild child, long timeout, TimeUnit unit) {
            super(timeout, unit);
            this.child = child;
        }

        @Override
        void started(Process process, Path output) throws IOException {
            child.process = process;
            child.handle = process.toHandle();
            child.output = output;
            child.channel = child.server.accept();
            child.channel.setSoTimeout((int) BOUND_MILLIS);
            DataInputStream input = new DataInputStream(child.channel.getInputStream());
            assertEquals(FIXTURE, input.readUTF());
            long pid = input.readLong();
            assertEquals(process.pid(), pid);
            assertEquals(child.handle.pid(), pid);
            assertNotEquals(ProcessHandle.current().pid(), pid);
            assertTrue(process.isAlive());
            assertTrue(child.handle.isAlive());
            assertTrue(Files.exists(child.fixture));
            child.ready.countDown();
        }

        @Override
        void terminate(Process process) {
            assertFalse(finished, "settled cleanup repeated termination");
            assertSame(child.process, process);
            super.terminate(process);
        }

        @Override
        int await(Process process) throws InterruptedException {
            assertFalse(finished, "settled cleanup repeated waiting");
            assertSame(child.process, process);
            int exit = super.await(process);
            assertFalse(process.isAlive());
            assertFalse(child.handle.isAlive());
            waitObserved = true;
            return exit;
        }

        void assertRetired() {
            assertNotNull(child.process);
            assertFalse(child.process.isAlive(), "child still alive at retirement");
            assertFalse(child.handle.isAlive(), "direct child handle still alive");
            child.process.exitValue();
            if (cleanupWaitRequired) {
                assertTrue(waitObserved, "helper has not completed the actual cleanup wait");
            } else {
                assertTrue(directWaitObserved, "terminal child not independently awaited");
            }
        }

        final void observeOutputRetirement(Path output) throws IOException {
            assertFalse(finished, "settled cleanup repeated output deletion");
            assertSame(child.output, output);
            assertTrue(Files.exists(output));
            assertTrue(Files.exists(child.fixture), "fixture released before capture");
            assertFalse(child.process.isAlive(), "capture deletion while child alive");
            assertFalse(child.handle.isAlive());
            try {
                assertTrue(child.process.waitFor(0, TimeUnit.MILLISECONDS));
                directWaitObserved = true;
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                throw new IOException("interrupted observing terminal child", interrupted);
            }
            assertRetired();
            outputObserved = true;
        }

        @Override
        void deleteOutput(Path output) throws IOException {
            observeOutputRetirement(output);
            super.deleteOutput(output);
        }
    }

    private static final class StartupCompletion extends ChildJvm.Completion
            implements AutoCloseable {
        private final IOException deletion;
        Path output;
        Process unexpected;
        boolean started;
        boolean finished;

        StartupCompletion(IOException deletion) {
            super(1, TimeUnit.MILLISECONDS);
            this.deletion = deletion;
        }

        @Override
        void started(Process process, Path capture) {
            unexpected = process;
            output = capture;
            started = true;
            throw new AssertionError("invalid command unexpectedly started a process");
        }

        @Override
        void deleteOutput(Path capture) throws IOException {
            assertFalse(finished, "settled pre-start cleanup repeated output deletion");
            output = capture;
            assertTrue(Files.exists(capture));
            assertFalse(started);
            if (deletion != null) {
                throw deletion;
            }
            super.deleteOutput(capture);
        }

        @Override
        public void close() throws IOException {
            reap(unexpected);
            if (output != null) {
                Files.deleteIfExists(output);
            }
        }
    }

    private static final class Invocation implements AutoCloseable {
        private final Observed completion;
        final Thread worker;
        Throwable failure;
        Throwable boundaryFailure;
        ChildJvm.Outcome outcome;
        boolean interrupted;

        Invocation(Observed completion) {
            this.completion = completion;
            worker = new Thread(this::run, "child-jvm-invocation");
        }

        private void run() {
            HeldChild child = completion.child;
            try {
                outcome = ChildJvm.run(HeldProbe.class, Map.of(), List.of(), completion,
                    child.fixture.toString(), Integer.toString(child.server.getLocalPort()));
            } catch (Throwable thrown) {
                failure = thrown;
            } finally {
                interrupted = Thread.currentThread().isInterrupted();
                try {
                    completion.assertRetired();
                    assertTrue(completion.outputObserved);
                    assertTrue(Files.exists(child.fixture));
                    Files.delete(child.fixture);
                } catch (Throwable thrown) {
                    boundaryFailure = thrown;
                    if (failure != null && failure != thrown) {
                        thrown.addSuppressed(failure);
                    }
                }
            }
        }

        @Override
        public void close() throws IOException {
            if (worker.isAlive()) {
                worker.interrupt();
                IOException failure = null;
                try {
                    completion.child.release();
                } catch (IOException thrown) {
                    failure = thrown;
                }
                try {
                    completion.child.retire();
                } catch (IOException thrown) {
                    failure = combine(failure, thrown);
                }
                failure = join(worker, failure);
                if (failure != null) {
                    throw failure;
                }
            }
        }
    }

    private static final class HeldChild implements AutoCloseable {
        final Path fixture;
        final ServerSocket server;
        final CountDownLatch ready = new CountDownLatch(1);
        volatile Process process;
        ProcessHandle handle;
        Path output;
        Socket channel;
        boolean retired;

        HeldChild() throws IOException {
            fixture = Files.createTempFile("child-jvm-fixture-", ".txt");
            ServerSocket opened = null;
            try {
                Files.writeString(fixture, FIXTURE);
                opened = new ServerSocket();
                opened.bind(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0));
                opened.setSoTimeout((int) BOUND_MILLIS);
                server = opened;
            } catch (IOException | RuntimeException | Error thrown) {
                if (opened != null) {
                    try {
                        opened.close();
                    } catch (IOException cleanup) {
                        thrown.addSuppressed(cleanup);
                    }
                }
                try {
                    Files.deleteIfExists(fixture);
                } catch (IOException cleanup) {
                    thrown.addSuppressed(cleanup);
                }
                throw thrown;
            }
        }

        void release() throws IOException {
            if (channel != null) {
                channel.close();
            }
        }

        void retire() throws IOException {
            reap(process);
            retired = true;
        }

        @Override
        public void close() throws IOException {
            IOException failure = null;
            try {
                release();
            } catch (IOException thrown) {
                failure = thrown;
            }
            try {
                server.close();
            } catch (IOException thrown) {
                failure = combine(failure, thrown);
            }
            try {
                retire();
            } catch (IOException thrown) {
                failure = combine(failure, thrown);
            }
            if (retired) {
                for (Path path : output == null ? List.of(fixture) : List.of(fixture, output)) {
                    try {
                        Files.deleteIfExists(path);
                    } catch (IOException thrown) {
                        failure = combine(failure, thrown);
                    }
                }
            }
            if (failure != null) {
                throw failure;
            }
        }
    }

    private static void reap(Process retained) throws IOException {
        if (retained == null) {
            return;
        }
        boolean interrupted = Thread.interrupted();
        IOException failure = null;
        long deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(BOUND_MILLIS);
        try {
            if (retained.isAlive()) {
                retained.destroyForcibly();
            }
            boolean retired = false;
            while (!retired) {
                long remaining = deadline - System.nanoTime();
                if (remaining <= 0) {
                    failure = combine(failure, new IOException("test-owned child not reaped"));
                    break;
                }
                try {
                    retired = retained.waitFor(remaining, TimeUnit.NANOSECONDS);
                } catch (InterruptedException thrown) {
                    interrupted = true;
                    failure = combine(failure,
                        new IOException("interrupted reaping test-owned child", thrown));
                }
            }
        } finally {
            if (interrupted) {
                Thread.currentThread().interrupt();
            }
        }
        if (failure != null) {
            throw failure;
        }
    }

    private static IOException join(Thread worker, IOException failure) {
        boolean interrupted = Thread.interrupted();
        long deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(BOUND_MILLIS);
        try {
            while (worker.isAlive()) {
                long remaining = deadline - System.nanoTime();
                if (remaining <= 0) {
                    return combine(failure, new IOException("invoking worker did not retire"));
                }
                try {
                    TimeUnit.NANOSECONDS.timedJoin(worker, remaining);
                } catch (InterruptedException thrown) {
                    interrupted = true;
                    failure = combine(failure,
                        new IOException("interrupted joining invoking worker", thrown));
                }
            }
            return failure;
        } finally {
            if (interrupted) {
                Thread.currentThread().interrupt();
            }
        }
    }

    private static IOException combine(IOException primary, IOException secondary) {
        if (primary == null) {
            return secondary;
        }
        if (primary != secondary) {
            primary.addSuppressed(secondary);
        }
        return primary;
    }

    /** Child probe that exits successfully without output. */
    public static final class ZeroProbe {
        /**
         * Exits successfully without output.
         *
         * @param arguments unused command-line arguments
         */
        public static void main(String[] arguments) {
        }
    }

    /** Child probe that reports fixture contents and its PID, then waits for release. */
    public static final class HeldProbe {
        /**
         * Reports readiness to the parent and waits for release.
         *
         * @param arguments fixture path at index 0 and loopback server port at index 1
         */
        public static void main(String[] arguments) throws IOException {
            String fixture = Files.readString(Path.of(arguments[0]));
            try (Socket socket = new Socket()) {
                socket.connect(new InetSocketAddress(InetAddress.getLoopbackAddress(),
                    Integer.parseInt(arguments[1])), (int) BOUND_MILLIS);
                socket.setSoTimeout((int) (3 * BOUND_MILLIS));
                DataOutputStream output = new DataOutputStream(socket.getOutputStream());
                output.writeUTF(fixture);
                output.writeLong(ProcessHandle.current().pid());
                output.flush();
                socket.getInputStream().read();
            }
        }
    }
}

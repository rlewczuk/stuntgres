package org.stuntgres.jdbc;

import static java.util.concurrent.TimeUnit.MILLISECONDS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.FutureTask;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicIntegerArray;
import java.util.concurrent.atomic.AtomicReference;
import java.util.concurrent.atomic.AtomicReferenceArray;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.testing.Waits;

@UnitTest
class CancelTimerTest {
    private static final long WAIT_MILLIS = 3_000;

    @Test
    @Timeout(20)
    void runsOnce() throws Exception {
        AtomicInteger runs = new AtomicInteger();
        AtomicReference<Thread> worker = new AtomicReference<>();
        CountDownLatch ran = new CountDownLatch(1);
        CountDownLatch followed = new CountDownLatch(1);
        Object task = CancelTimer.schedule(() -> {
            worker.set(Thread.currentThread());
            runs.incrementAndGet();
            ran.countDown();
        }, 10);
        Object follower = null;
        try {
            await(ran, "scheduled callback did not run");
            Thread firstWorker = worker.get();
            assertEquals("stuntgres-jdbc-timer", firstWorker.getName());
            assertTrue(firstWorker.isDaemon());
            assertNull(firstWorker.getContextClassLoader());
            firstWorker.join(WAIT_MILLIS);
            assertFalse(firstWorker.isAlive(), "idle timer worker did not retire");

            follower = CancelTimer.schedule(() -> {
                worker.set(Thread.currentThread());
                followed.countDown();
            }, 20);
            await(followed, "replacement timer worker did not run the follower");

            assertEquals(1, runs.get());
            Thread secondWorker = worker.get();
            assertNotSame(firstWorker, secondWorker);
            assertTrue(secondWorker.isDaemon());
        } finally {
            cancelWithinBound(task, follower);
        }
    }

    @Test
    @Timeout(20)
    void cancelBeforeRun() throws Exception {
        CountDownLatch entered = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        AtomicBoolean released = new AtomicBoolean();
        CountDownLatch followed = new CountDownLatch(1);
        AtomicInteger futureRuns = new AtomicInteger();
        AtomicInteger dueRuns = new AtomicInteger();
        Object blocker = CancelTimer.schedule(() -> hold(entered, release, released), 1);
        Object future = null;
        Object due = null;
        Object follower = null;
        try {
            await(entered, "timer worker did not enter the blocker");
            future = CancelTimer.schedule(futureRuns::incrementAndGet, 60_000);
            // A zero-delay task is already due, but the worker cannot claim it yet.
            due = CancelTimer.schedule(dueRuns::incrementAndGet, 0);
            cancelWithinBound(future, due);
            future = null;
            due = null;
            follower = CancelTimer.schedule(followed::countDown, 0);
            release.countDown();
            await(followed, "uncanceled follower did not run");

            assertTrue(released.get(), "worker did not wait for release");
            assertEquals(0, futureRuns.get(), "canceled 60-second task ran");
            assertEquals(0, dueRuns.get(), "canceled already-due task ran");
        } finally {
            release.countDown();
            cancelWithinBound(blocker, future, due, follower);
        }
    }

    @Test
    @Timeout(20)
    void cancelWaitsForARunningTask() throws Exception {
        CountDownLatch entered = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch exited = new CountDownLatch(1);
        AtomicBoolean released = new AtomicBoolean();
        Object task = CancelTimer.schedule(() -> {
            try {
                hold(entered, release, released);
            } finally {
                exited.countDown();
            }
        }, 1);
        FutureTask<Boolean> stopped = new FutureTask<>(() -> {
            Thread.currentThread().interrupt();
            CancelTimer.cancel(task);
            assertEquals(0, exited.getCount(), "cancel returned before the callback exited");
            return Thread.currentThread().isInterrupted();
        });
        Thread stopper = daemon(stopped, "cancel-timer-test-stopper");
        try {
            await(entered, "timer callback did not start");
            stopper.start();
            Waits.until(WAIT_MILLIS, "stopper to wait in cancel", () -> {
                Thread.State state = stopper.getState();
                return stopped.isDone() || state == Thread.State.WAITING
                        || state == Thread.State.TIMED_WAITING;
            });
            assertFalse(stopped.isDone(), "cancel returned while the callback was held");
            assertEquals(1, exited.getCount(), "callback exited before release");

            release.countDown();
            assertTrue(stopped.get(WAIT_MILLIS, MILLISECONDS), "stopper lost its interrupt bit");
            assertTrue(released.get(), "callback was interrupted or did not observe release");
        } finally {
            release.countDown();
            if (stopper.getState() == Thread.State.NEW) {
                cancelWithinBound(task);
            } else {
                stopper.join(WAIT_MILLIS);
                assertFalse(stopper.isAlive(), "stopper did not finish after release");
            }
        }
    }

    @Test
    @Timeout(20)
    void manyTasks() throws Exception {
        int count = 100;
        CountDownLatch completed = new CountDownLatch(count);
        AtomicIntegerArray runs = new AtomicIntegerArray(count);
        AtomicReferenceArray<Thread> workers = new AtomicReferenceArray<>(count);
        Object[] tasks = new Object[count];
        try {
            for (int i = 0; i < count; i++) {
                int index = i;
                tasks[i] = CancelTimer.schedule(() -> {
                    workers.set(index, Thread.currentThread());
                    runs.incrementAndGet(index);
                    completed.countDown();
                }, 1 + i % 20);
            }
            await(completed, "not all scheduled callbacks ran");

            Thread shared = workers.get(0);
            assertNotNull(shared);
            assertTrue(shared.isDaemon());
            for (int i = 0; i < count; i++) {
                assertEquals(1, runs.get(i), "callback " + i + " run count");
                assertSame(shared, workers.get(i), "callback " + i + " did not share the worker");
            }
        } finally {
            cancelWithinBound(tasks);
        }
    }

    private static void await(CountDownLatch latch, String message) throws InterruptedException {
        assertTrue(latch.await(WAIT_MILLIS, MILLISECONDS), message);
    }

    private static void hold(CountDownLatch entered, CountDownLatch release,
                             AtomicBoolean released) {
        entered.countDown();
        try {
            released.set(release.await(10, SECONDS) && !Thread.currentThread().isInterrupted());
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        }
    }

    private static void cancelWithinBound(Object... tasks) throws Exception {
        FutureTask<Void> cancellation = new FutureTask<>(() -> {
            for (Object task : tasks) {
                if (task != null) {
                    CancelTimer.cancel(task);
                }
            }
            return null;
        });
        daemon(cancellation, "cancel-timer-test-cleanup").start();
        cancellation.get(WAIT_MILLIS, MILLISECONDS);
    }

    private static Thread daemon(Runnable runnable, String name) {
        Thread thread = new Thread(runnable, name);
        thread.setDaemon(true);
        return thread;
    }
}

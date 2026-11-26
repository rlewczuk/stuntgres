package org.stuntgres.jdbc;

import java.util.concurrent.RunnableScheduledFuture;
import java.util.concurrent.ScheduledThreadPoolExecutor;
import java.util.concurrent.TimeUnit;

/** Schedules one-shot cancellation callbacks on a shared daemon. */
final class CancelTimer {
    private static final ScheduledThreadPoolExecutor EXECUTOR = createExecutor();

    private CancelTimer() {
    }

    static Object schedule(Runnable action, long delayMillis) {
        Task task = new Task();
        synchronized (task) {
            try {
                EXECUTOR.schedule(task, delayMillis, TimeUnit.MILLISECONDS);
            } catch (RuntimeException | Error failure) {
                task.disarm();
                throw failure;
            }
            task.pending = action;
        }
        return task;
    }

    static void cancel(Object handle) {
        ((Task) handle).cancel();
    }

    private static ScheduledThreadPoolExecutor createExecutor() {
        ScheduledThreadPoolExecutor executor = new TimerExecutor();
        // Bound replacements even when worker retirement races with submission.
        executor.setMaximumPoolSize(1);
        executor.setRemoveOnCancelPolicy(true);
        // The JDK retains the last worker while delayed work is still queued.
        executor.setKeepAliveTime(1, TimeUnit.SECONDS);
        executor.allowCoreThreadTimeOut(true);
        return executor;
    }

    private static final class TimerExecutor extends ScheduledThreadPoolExecutor {
        private TimerExecutor() {
            super(1, runnable -> {
                Thread thread = new Thread(null, runnable, "stuntgres-jdbc-timer", 0, false);
                thread.setDaemon(true);
                thread.setContextClassLoader(null);
                return thread;
            });
        }

        @Override
        protected <V> RunnableScheduledFuture<V> decorateTask(
                Runnable runnable, RunnableScheduledFuture<V> future) {
            // schedule holds the task monitor here, before the JDK enqueues the future.
            ((Task) runnable).future = future;
            return future;
        }
    }

    private static final class Task implements Runnable {
        // Guarded by this monitor. Claiming a callback detaches it from the handle.
        private Runnable pending;
        private RunnableScheduledFuture<?> future;
        private boolean running;

        /** Claims the pending callback and runs it without holding the task monitor. */
        @Override
        public void run() {
            Runnable action;
            synchronized (this) {
                action = pending;
                if (action == null) {
                    return;
                }
                pending = null;
                running = true;
            }
            try {
                action.run();
            } finally {
                synchronized (this) {
                    running = false;
                    notifyAll();
                }
            }
        }

        // The caller holds the task monitor.
        private void disarm() {
            pending = null;
            if (future != null) {
                future.cancel(false);
                future = null;
            }
        }

        private void cancel() {
            boolean interrupted = false;
            try {
                synchronized (this) {
                    disarm();
                    if (!running) {
                        return;
                    }
                    interrupted = Thread.interrupted();
                    while (running) {
                        try {
                            wait();
                        } catch (InterruptedException ignored) {
                            interrupted = true;
                        }
                    }
                }
            } finally {
                if (interrupted) {
                    Thread.currentThread().interrupt();
                }
            }
        }
    }
}

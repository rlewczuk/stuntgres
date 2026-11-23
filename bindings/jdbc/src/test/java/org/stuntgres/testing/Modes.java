package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.extension.ExtendWith;

/** Runs a test class or method only in the listed modes; elsewhere it is reported as skipped. */
@Target({ElementType.TYPE, ElementType.METHOD})
@Retention(RetentionPolicy.RUNTIME)
@ExtendWith(GateCondition.class)
public @interface Modes {
    /**
     * The modes the test runs in.
     *
     * @return one or more modes
     */
    Mode[] value();
}

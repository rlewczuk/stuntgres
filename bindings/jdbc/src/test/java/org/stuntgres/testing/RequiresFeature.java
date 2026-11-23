package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.extension.ExtendWith;

/**
 * Runs a test class or method only when the loaded target library has an optional
 * function; elsewhere (and in reference mode) it is reported as skipped.
 */
@Target({ElementType.TYPE, ElementType.METHOD})
@Retention(RetentionPolicy.RUNTIME)
@ExtendWith(GateCondition.class)
public @interface RequiresFeature {
    /**
     * The feature the test needs.
     *
     * @return a constant of {@code org.stuntgres.pq.Feature}
     */
    int value();
}

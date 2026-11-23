package org.stuntgres.testing;

import java.util.Arrays;
import java.util.Optional;
import org.junit.jupiter.api.extension.ConditionEvaluationResult;
import org.junit.jupiter.api.extension.ExecutionCondition;
import org.junit.jupiter.api.extension.ExtensionContext;
import org.junit.platform.commons.support.AnnotationSupport;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;

/** Evaluates {@link Modes} and {@link RequiresFeature}: the only skips of the suite. */
public final class GateCondition implements ExecutionCondition {
    /** Created by JUnit. */
    public GateCondition() {
    }

    @Override
    public ConditionEvaluationResult evaluateExecutionCondition(ExtensionContext context) {
        Optional<Modes> modes = AnnotationSupport.findAnnotation(context.getElement(), Modes.class);
        Mode mode = Mode.current();
        if (modes.isPresent() && !Arrays.asList(modes.get().value()).contains(mode)) {
            return ConditionEvaluationResult.disabled("not run in " + mode + " mode");
        }
        Optional<RequiresFeature> feature =
            AnnotationSupport.findAnnotation(context.getElement(), RequiresFeature.class);
        if (feature.isPresent()) {
            int wanted = feature.get().value();
            if (mode == Mode.UNIT || mode == Mode.REFERENCE) {
                return ConditionEvaluationResult.disabled("no target library in " + mode + " mode");
            }
            try {
                NativeLoader.ensureLoaded();
            } catch (PqException e) {
                throw new IllegalStateException(e);
            }
            if (!PqLibrary.hasFeature(wanted)) {
                return ConditionEvaluationResult.disabled(
                    "the loaded library has no " + Feature.name(wanted));
            }
        }
        return ConditionEvaluationResult.enabled("gates passed");
    }
}

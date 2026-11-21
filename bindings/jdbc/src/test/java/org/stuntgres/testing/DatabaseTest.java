package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Inherited;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.extension.ExtendWith;

/**
 * A test class that needs a database. The class gets isolated database state of its
 * own: declare a parameter of type {@link TestDatabase} in the constructor, a
 * lifecycle method or a test method. Runs in oracle, server and native mode, and in
 * reference mode when the class also carries {@link ReferenceToo}.
 */
@Target(ElementType.TYPE)
@Retention(RetentionPolicy.RUNTIME)
@Inherited
@Tag("db")
@ExtendWith(DatabaseExtension.class)
public @interface DatabaseTest {
}

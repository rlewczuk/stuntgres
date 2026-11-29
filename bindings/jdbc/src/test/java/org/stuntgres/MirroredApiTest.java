package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.lang.reflect.Array;
import java.lang.reflect.Constructor;
import java.lang.reflect.Field;
import java.lang.reflect.GenericArrayType;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.lang.reflect.ParameterizedType;
import java.lang.reflect.Type;
import java.lang.reflect.TypeVariable;
import java.lang.reflect.WildcardType;
import java.net.URISyntaxException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/**
 * Holds the driver to the public signatures of the pgjdbc extension API it mirrors. The
 * resource lists one required member per line as {@code type|signature}; its second block
 * lists the types and members that are deliberately not mirrored with their reasons.
 */
@UnitTest
class MirroredApiTest {
    private static final String RESOURCE = "/org/stuntgres/mirrored-api.txt";

    @Test
    void everyMember() throws Exception {
        List<Entry> entries = entries();
        assertTrue(entries.size() > 600, "the resource lists only " + entries.size() + " entries");
        List<String> missing = new ArrayList<>();
        int required = 0;
        for (Entry entry : entries) {
            if (entry.reason != null) {
                continue;
            }
            required++;
            Class<?> type;
            try {
                type = Class.forName(entry.type, false, getClass().getClassLoader());
            } catch (ClassNotFoundException e) {
                missing.add(entry.type + " does not exist");
                continue;
            }
            String problem;
            try {
                problem = Signature.parse(entry.signature).present(type);
            } catch (ClassNotFoundException e) {
                problem = "signature type " + e.getMessage() + " is absent";
            }
            if (problem != null) {
                missing.add(entry.type + "|" + entry.signature + ": " + problem);
            }
        }
        assertTrue(required > 800, "only " + required + " members were checked");
        if (!missing.isEmpty()) {
            fail("The driver does not declare " + missing.size() + " mirrored member(s):\n"
                    + String.join("\n", missing));
        }
    }

    @Test
    void exclusions() throws Exception {
        List<String> unexpected = new ArrayList<>();
        int checked = 0;
        for (Entry entry : entries()) {
            if (entry.reason == null) {
                continue;
            }
            checked++;
            if (entry.signature.isEmpty()) {
                try {
                    Class.forName(entry.type, false, getClass().getClassLoader());
                    unexpected.add(entry.type + " exists but is excluded: " + entry.reason);
                } catch (ClassNotFoundException expected) {
                    // The excluded type is absent, as it must be.
                }
                continue;
            }
            Class<?> type;
            try {
                type = Class.forName(entry.type, false, getClass().getClassLoader());
            } catch (ClassNotFoundException e) {
                unexpected.add(entry.type + " does not exist");
                continue;
            }
            Signature signature = Signature.parse(entry.signature);
            String problem;
            try {
                problem = signature.present(type);
            } catch (ClassNotFoundException e) {
                problem = "signature type " + e.getMessage() + " is absent";
            }
            if (signature.alterUserPassword) {
                if (problem != null) {
                    unexpected.add(entry.type + "|" + entry.signature
                            + " must be present although its behavior is not mirrored: "
                            + problem);
                }
            } else if (problem == null) {
                unexpected.add(entry.type + "|" + entry.signature + " exists but is excluded: "
                        + entry.reason);
            }
        }
        assertTrue(checked > 50, "only " + checked + " exclusions were checked");
        if (!unexpected.isEmpty()) {
            fail("The resource excludes " + unexpected.size() + " item(s) the driver still has:\n"
                    + String.join("\n", unexpected));
        }
    }

    @Test
    void noForeignPackage() throws Exception {
        URL url = getClass().getClassLoader().getResource("org/stuntgres/Driver.class");
        if (url == null || !"file".equals(url.getProtocol())) {
            fail("cannot locate the driver classes: " + url);
        }
        Path root;
        try {
            root = Paths.get(url.toURI()).getParent().getParent().getParent();
        } catch (URISyntaxException e) {
            throw new AssertionError(e);
        }
        assertTrue(Files.isDirectory(root), "not a class directory: " + root);
        List<String> names = new ArrayList<>();
        try (Stream<Path> files = Files.walk(root.resolve("org/stuntgres"))) {
            files.filter(p -> p.toString().endsWith(".class"))
                    .filter(p -> !p.getFileName().toString().equals("package-info.class"))
                    .forEach(p -> names.add(className(root, p)));
        }
        assertTrue(names.size() > 200, "only " + names.size() + " driver classes found");
        List<String> foreign = new ArrayList<>();
        int publicTypes = 0;
        int members = 0;
        for (String name : names) {
            Class<?> type = Class.forName(name, false, getClass().getClassLoader());
            if (Modifier.isPublic(type.getModifiers())) {
                publicTypes++;
                members += checkType(type, foreign);
            }
        }
        assertTrue(publicTypes > 50, "only " + publicTypes + " public driver types checked");
        assertTrue(members > 500, "only " + members + " driver members inspected");
        if (!foreign.isEmpty()) {
            fail("Public driver types refer to org.postgresql classes after checking "
                    + publicTypes + " types and " + members + " members:\n"
                    + String.join("\n", foreign));
        }
    }

    private static String className(Path root, Path file) {
        String relative = root.relativize(file).toString();
        return relative.substring(0, relative.length() - ".class".length())
                .replace(java.io.File.separatorChar, '.');
    }

    private static int checkType(Class<?> type, List<String> foreign) {
        int members = 0;
        checkTypes(type.getGenericSuperclass(), type, "superclass", foreign);
        for (Type i : type.getGenericInterfaces()) {
            checkTypes(i, type, "interface", foreign);
        }
        for (TypeVariable<?> variable : type.getTypeParameters()) {
            for (Type bound : variable.getBounds()) {
                checkTypes(bound, type, "bound", foreign);
            }
        }
        for (Method method : type.getDeclaredMethods()) {
            if (!visible(method.getModifiers())) {
                continue;
            }
            members++;
            checkTypes(method.getGenericReturnType(), type, method.getName(), foreign);
            for (Type parameter : method.getGenericParameterTypes()) {
                checkTypes(parameter, type, method.getName(), foreign);
            }
        }
        for (Constructor<?> constructor : type.getDeclaredConstructors()) {
            if (!visible(constructor.getModifiers())) {
                continue;
            }
            members++;
            for (Type parameter : constructor.getGenericParameterTypes()) {
                checkTypes(parameter, type, "<init>", foreign);
            }
        }
        for (Field field : type.getDeclaredFields()) {
            if (visible(field.getModifiers())) {
                members++;
                checkTypes(field.getGenericType(), type, field.getName(), foreign);
            }
        }
        return members;
    }

    private static void checkTypes(Type type, Class<?> owner, String member, List<String> foreign) {
        if (type instanceof Class<?> c) {
            if (c.isArray()) {
                checkTypes(c.getComponentType(), owner, member, foreign);
            } else if (c.getName().startsWith("org.postgresql.")) {
                foreign.add(owner.getName() + " " + member + ": " + c.getName());
            }
        } else if (type instanceof ParameterizedType p) {
            checkTypes(p.getRawType(), owner, member, foreign);
            for (Type argument : p.getActualTypeArguments()) {
                checkTypes(argument, owner, member, foreign);
            }
        } else if (type instanceof GenericArrayType a) {
            checkTypes(a.getGenericComponentType(), owner, member, foreign);
        } else if (type instanceof WildcardType w) {
            for (Type bound : w.getUpperBounds()) {
                checkTypes(bound, owner, member, foreign);
            }
            for (Type bound : w.getLowerBounds()) {
                checkTypes(bound, owner, member, foreign);
            }
        } else if (type instanceof TypeVariable<?> v) {
            for (Type bound : v.getBounds()) {
                if (bound != v) {
                    checkTypes(bound, owner, member, foreign);
                }
            }
        }
    }

    private static List<Entry> entries() throws IOException {
        try (InputStream in = MirroredApiTest.class.getResourceAsStream(RESOURCE)) {
            if (in == null) {
                throw new AssertionError("resource " + RESOURCE + " is missing");
            }
            List<Entry> entries = new ArrayList<>();
            Set<String> seen = new LinkedHashSet<>();
            try (BufferedReader reader = new BufferedReader(
                    new InputStreamReader(in, StandardCharsets.UTF_8))) {
                String line;
                while ((line = reader.readLine()) != null) {
                    String text = line.trim();
                    if (text.isEmpty() || text.startsWith("#")) {
                        continue;
                    }
                    String[] parts = text.split("\\|", 3);
                    if (parts.length != 2 && parts.length != 3) {
                        throw new AssertionError("cannot parse resource line: " + line);
                    }
                    Entry entry = new Entry(parts[0], parts[1],
                            parts.length == 3 ? parts[2] : null);
                    if (!seen.add(entry.type + "|" + entry.signature)) {
                        throw new AssertionError("duplicate resource line: " + line);
                    }
                    entries.add(entry);
                }
            }
            return entries;
        }
    }

    private static boolean visible(int modifiers) {
        return Modifier.isPublic(modifiers) || Modifier.isProtected(modifiers);
    }

    private record Entry(String type, String signature, String reason) {
    }

    /** One parsed member signature of the resource. */
    private static final class Signature {
        private final String returnType;
        private final String name;
        private final String[] parameters;
        private final boolean method;
        private final boolean isStatic;
        private final boolean alterUserPassword;

        private Signature(String returnType, String name, String[] parameters, boolean method,
                boolean isStatic) {
            this.returnType = returnType;
            this.name = name;
            this.parameters = parameters;
            this.method = method;
            this.isStatic = isStatic;
            this.alterUserPassword = method && name.equals("alterUserPassword");
        }

        static Signature parse(String text) {
            String body = text;
            boolean isStatic = false;
            if (body.startsWith("static ")) {
                isStatic = true;
                body = body.substring("static ".length());
            }
            int open = body.indexOf('(');
            if (open < 0) {
                int split = body.lastIndexOf(' ');
                return new Signature(body.substring(0, split), body.substring(split + 1),
                        new String[0], false, isStatic);
            }
            int close = body.lastIndexOf(')');
            String head = body.substring(0, open);
            int split = head.lastIndexOf(' ');
            String inside = body.substring(open + 1, close);
            String[] params = inside.isEmpty() ? new String[0] : inside.split(",");
            return new Signature(head.substring(0, split), head.substring(split + 1), params,
                    true, isStatic);
        }

        /** Returns null when the type has the member, else a short reason. */
        String present(Class<?> type) throws ClassNotFoundException {
            if (method) {
                Method found = findMethod(type, name, classes(parameters));
                if (found == null) {
                    return "method absent";
                }
                String actual = typeName(found.getReturnType());
                if (!actual.equals(returnType)) {
                    return "return type " + actual;
                }
                if (Modifier.isStatic(found.getModifiers()) != isStatic) {
                    return "static mismatch";
                }
                return null;
            }
            Field found = findField(type, name);
            if (found == null) {
                return "field absent";
            }
            String actual = typeName(found.getType());
            if (!actual.equals(returnType)) {
                return "field type " + actual;
            }
            if (Modifier.isStatic(found.getModifiers()) != isStatic) {
                return "static mismatch";
            }
            return null;
        }

        private static Class<?>[] classes(String[] names) throws ClassNotFoundException {
            Class<?>[] types = new Class<?>[names.length];
            for (int i = 0; i < names.length; i++) {
                types[i] = type(names[i].trim());
            }
            return types;
        }

        private static Class<?> type(String text) throws ClassNotFoundException {
            if (text.endsWith("[]")) {
                Class<?> component = type(text.substring(0, text.length() - 2));
                return Array.newInstance(component, 0).getClass();
            }
            switch (text) {
                case "boolean":
                    return boolean.class;
                case "byte":
                    return byte.class;
                case "char":
                    return char.class;
                case "double":
                    return double.class;
                case "float":
                    return float.class;
                case "int":
                    return int.class;
                case "long":
                    return long.class;
                case "short":
                    return short.class;
                case "void":
                    return void.class;
                default:
                    return Class.forName(text, false, MirroredApiTest.class.getClassLoader());
            }
        }

        private static Method findMethod(Class<?> type, String name, Class<?>[] params) {
            for (Class<?> c = type; c != null; c = c.getSuperclass()) {
                for (Method m : c.getDeclaredMethods()) {
                    if (m.getName().equals(name) && visible(m.getModifiers())
                            && sameParams(m.getParameterTypes(), params)) {
                        return m;
                    }
                }
                for (Class<?> i : c.getInterfaces()) {
                    Method m = findMethod(i, name, params);
                    if (m != null) {
                        return m;
                    }
                }
            }
            for (Class<?> i : type.getInterfaces()) {
                Method m = findMethod(i, name, params);
                if (m != null) {
                    return m;
                }
            }
            return null;
        }

        private static Field findField(Class<?> type, String name) {
            for (Class<?> c = type; c != null; c = c.getSuperclass()) {
                for (Field f : c.getDeclaredFields()) {
                    if (f.getName().equals(name) && visible(f.getModifiers())) {
                        return f;
                    }
                }
            }
            return null;
        }

        private static boolean sameParams(Class<?>[] left, Class<?>[] right) {
            if (left.length != right.length) {
                return false;
            }
            for (int i = 0; i < left.length; i++) {
                if (!typeName(left[i]).equals(typeName(right[i]))) {
                    return false;
                }
            }
            return true;
        }

        private static String typeName(Class<?> t) {
            if (t.isArray()) {
                return typeName(t.getComponentType()) + "[]";
            }
            return t.getName();
        }
    }
}
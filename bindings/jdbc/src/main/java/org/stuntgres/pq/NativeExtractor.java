package org.stuntgres.pq;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.DirectoryStream;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.attribute.FileTime;
import java.nio.file.attribute.PosixFilePermission;
import java.nio.file.attribute.PosixFilePermissions;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.TimeUnit;

/**
 * Copies the native files of the class path (META-INF/native/linux-ARCH/) to a
 * private directory named after their checksums, once per version.
 */
final class NativeExtractor {
    private static final long STALE_MILLIS = TimeUnit.DAYS.toMillis(30);

    private NativeExtractor() {
    }

    /** Reads the checksum list: file name to lower-case hexadecimal SHA-256. */
    static Map<String, String> readIndex(InputStream in) throws IOException {
        Map<String, String> sums = new HashMap<>();
        String text = new String(in.readAllBytes(), StandardCharsets.US_ASCII);
        for (String line : text.split("\n")) {
            int space = line.indexOf(' ');
            if (space == 64) {
                sums.put(line.substring(space).trim().replace("*", ""), line.substring(0, 64));
            }
        }
        return sums;
    }

    /** The directory extracted files live in: user-private, created when missing. */
    static Path cacheBase() throws PqException {
        List<Path> candidates = new ArrayList<>();
        String explicit = System.getProperty(NativeLoader.CACHE_PROPERTY);
        if (explicit != null) {
            candidates.add(Paths.get(explicit));
        } else {
            String xdg = System.getenv("XDG_CACHE_HOME");
            if (xdg != null && xdg.startsWith("/")) {
                candidates.add(Paths.get(xdg, "stuntgres-jdbc"));
            }
            candidates.add(Paths.get(System.getProperty("user.home", "/"), ".cache",
                "stuntgres-jdbc"));
            candidates.add(Paths.get(System.getProperty("java.io.tmpdir", "/tmp"),
                "stuntgres-jdbc-" + System.getProperty("user.name", "user")));
        }
        String reason = "";
        for (Path dir : candidates) {
            try {
                Files.createDirectories(dir,
                    PosixFilePermissions.asFileAttribute(
                        PosixFilePermissions.fromString("rwx------")));
                Set<PosixFilePermission> perms = Files.getPosixFilePermissions(dir);
                if (perms.contains(PosixFilePermission.GROUP_WRITE)
                        || perms.contains(PosixFilePermission.OTHERS_WRITE)
                        || !Files.getOwner(dir).getName().equals(
                            System.getProperty("user.name"))) {
                    reason = dir + " is not a private directory of this user";
                    continue;
                }
                if (Files.isWritable(dir)) {
                    return dir;
                }
                reason = dir + " is not writable";
            } catch (IOException | UnsupportedOperationException e) {
                reason = dir + ": " + e;
            }
        }
        throw NativeLoader.failed("no directory to extract them to (" + reason + "); set "
            + NativeLoader.CACHE_PROPERTY + " or " + NativeLoader.DIR_PROPERTY);
    }

    /** Extracts the native files of the class path and returns their directory. */
    static Path extract(String arch) throws PqException {
        String prefix = "/META-INF/native/linux-" + arch + "/";
        Map<String, String> sums;
        byte[] index;
        try (InputStream in =
                NativeExtractor.class.getResourceAsStream(prefix + NativeLoader.INDEX_NAME)) {
            if (in == null) {
                throw NativeLoader.failed("no native files for linux-" + arch
                    + " on the class path (META-INF/native/linux-" + arch + "/"
                    + NativeLoader.INDEX_NAME + ") and " + NativeLoader.DIR_PROPERTY
                    + " is not set");
            }
            index = in.readAllBytes();
            sums = readIndex(new ByteArrayInputStream(index));
        } catch (IOException e) {
            PqException failure = NativeLoader.failed("reading " + NativeLoader.INDEX_NAME
                + ": " + e.getMessage());
            failure.initCause(e);
            throw failure;
        }
        String[] names = {NativeLoader.SHIM_NAME, NativeLoader.LIBRARY_NAME};
        for (String name : names) {
            if (!sums.containsKey(name)) {
                throw NativeLoader.failed(NativeLoader.INDEX_NAME + " does not list " + name);
            }
        }
        Path base = cacheBase();
        Path dir = base.resolve(hex(sha256().digest(index)).substring(0, 32));
        try {
            boolean fresh = !Files.isDirectory(dir);
            Files.createDirectories(dir);
            try (TemporaryFiles staged = new TemporaryFiles()) {
                for (int i = 0; i < names.length; i++) {
                    if (!Files.isRegularFile(dir.resolve(names[i]))) {
                        staged.paths[i] = Files.createTempFile(dir, names[i], ".tmp");
                        extractFile(prefix + names[i], staged.paths[i], sums.get(names[i]));
                    }
                }
                for (int i = 0; i < names.length; i++) {
                    if (staged.paths[i] != null) {
                        try {
                            Files.createLink(dir.resolve(names[i]), staged.paths[i]);
                        } catch (FileAlreadyExistsException e) {
                            // A peer's final inode wins; never replace or roll it back.
                        }
                    }
                }
            }
            Files.setLastModifiedTime(dir, FileTime.fromMillis(System.currentTimeMillis()));
            if (fresh) {
                sweep(base, dir);
            }
        } catch (IOException e) {
            PqException failure = NativeLoader.failed("extracting to " + dir + ": " + e);
            failure.initCause(e);
            throw failure;
        }
        return dir;
    }

    /** Stages and validates one resource in an already-owned temporary; never publishes. */
    private static void extractFile(String resource, Path tmp, String sum)
            throws IOException, PqException {
        MessageDigest digest = sha256();
        try (InputStream in = NativeExtractor.class.getResourceAsStream(resource);
                OutputStream out = Files.newOutputStream(tmp)) {
            if (in == null) {
                throw NativeLoader.failed(resource.substring(1)
                    + " is not on the class path");
            }
            byte[] buffer = new byte[1 << 16];
            for (int n = in.read(buffer); n > 0; n = in.read(buffer)) {
                digest.update(buffer, 0, n);
                out.write(buffer, 0, n);
            }
            if (!hex(digest.digest()).equals(sum)) {
                throw NativeLoader.failed(resource.substring(1)
                    + " does not match its checksum");
            }
        }
        Files.setPosixFilePermissions(tmp, PosixFilePermissions.fromString("r-x------"));
    }

    /** Owns at most the shim and target temporaries, in that order. */
    private static final class TemporaryFiles implements AutoCloseable {
        private final Path[] paths = new Path[2];

        /** Deletes every owned temporary, preserving the first cleanup failure. */
        @Override
        public void close() throws IOException {
            Throwable first = null;
            for (Path path : paths) {
                if (path != null) {
                    try {
                        Files.deleteIfExists(path);
                    } catch (IOException | RuntimeException | Error e) {
                        if (first == null) {
                            first = e;
                        } else {
                            first.addSuppressed(e);
                        }
                    }
                }
            }
            if (first instanceof IOException) {
                throw (IOException) first;
            }
            if (first instanceof RuntimeException) {
                throw (RuntimeException) first;
            }
            if (first != null) {
                throw (Error) first;
            }
        }
    }

    /** Removes directories of other versions that nobody used for 30 days. */
    private static void sweep(Path base, Path keep) {
        long limit = System.currentTimeMillis() - STALE_MILLIS;
        try (DirectoryStream<Path> entries = Files.newDirectoryStream(base)) {
            for (Path entry : entries) {
                if (entry.equals(keep) || !Files.isDirectory(entry)
                        || Files.getLastModifiedTime(entry).toMillis() > limit) {
                    continue;
                }
                try (DirectoryStream<Path> files = Files.newDirectoryStream(entry)) {
                    for (Path file : files) {
                        Files.deleteIfExists(file);
                    }
                }
                Files.deleteIfExists(entry);
            }
        } catch (IOException e) {
            // Old directories stay; nothing depends on their removal.
        }
    }

    private static MessageDigest sha256() {
        try {
            return MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String hex(byte[] bytes) {
        StringBuilder text = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) {
            text.append(Character.forDigit((b >> 4) & 15, 16));
            text.append(Character.forDigit(b & 15, 16));
        }
        return text.toString();
    }
}

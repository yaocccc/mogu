package io.github.yaocccc.mogu;

import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.math.BigInteger;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Base64;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;
import java.util.zip.CRC32;
import java.util.zip.ZipEntry;
import java.util.zip.ZipException;
import java.util.zip.ZipFile;

/** App-private, immutable bundles. Only a successful local boot commits the active pointer. */
final class WebUpdateStore {
    static final int MAX_ZIP_BYTES = 4 << 20;
    static final int MAX_UNCOMPRESSED_BYTES = 16 << 20;
    static final int MAX_FILES = 256;
    private final Path root;
    private final Path state;
    private final String apkStamp;

    WebUpdateStore(File dir, String stamp) {
        root = dir.toPath();
        state = root.resolve("active");
        apkStamp = stamp;
    }

    static boolean isHex64(String value) {
        return value != null && value.matches("[0-9a-f]{64}");
    }

    static String sha256Hex(byte[] data) {
        try {
            byte[] hash = MessageDigest.getInstance("SHA-256").digest(data);
            return String.format(Locale.ROOT, "%064x", new BigInteger(1, hash));
        } catch (NoSuchAlgorithmException impossible) {
            throw new AssertionError(impossible);
        }
    }

    static byte[] decodeBase64Zip(String data) {
        if (data == null || data.isEmpty() || data.length() % 4 != 0 || data.length() > (MAX_ZIP_BYTES + 2) / 3 * 4)
            throw new IllegalArgumentException("Invalid archive length");
        byte[] bytes = Base64.getDecoder().decode(data);
        if (bytes.length > MAX_ZIP_BYTES) throw new IllegalArgumentException("Archive too large");
        return bytes;
    }

    static boolean isAllowedEntryName(String name) {
        return name != null && !name.contains("..") &&
            name.matches("index\\.html|favicon\\.svg|THIRD_PARTY_NOTICES\\.txt|assets/[\\w-][\\w.-]*\\.(js|css)");
    }

    // Only accept the exact bootstrap emitted by Mogu. The digest pins the
    // whole archive; this check prevents mixing up the local and hosted pages.
    private static boolean validIndex(Path dir, String id) throws IOException {
        Path index = dir.resolve("index.html");
        if (!Files.isRegularFile(index, LinkOption.NOFOLLOW_LINKS) || Files.size(index) > 65536) return false;
        String html = new String(Files.readAllBytes(index), StandardCharsets.UTF_8);
        String marker = "<head><meta name=\"mogu-android\" content=\"" + id + "\">";
        return html.contains(marker) && html.contains("</head>") && !html.contains("mogu-hosted") &&
            html.indexOf("mogu-android") == html.lastIndexOf("mogu-android");
    }

    File installBundle(String id, String sha256, String data) throws IOException {
        byte[] bytes = decodeBase64Zip(data);
        if (!isHex64(id) || !sha256Hex(bytes).equals(sha256)) throw new IllegalArgumentException("Invalid bundle");
        Files.createDirectories(root);
        Path stage = Files.createTempDirectory(root, ".stage-");
        try {
            Path archive = Files.write(stage.resolve(".zip"), bytes);
            Files.createDirectory(stage.resolve("assets"));
            try (ZipFile zip = new ZipFile(archive.toFile())) {
                if (zip.size() > MAX_FILES) throw new IllegalArgumentException("Too many files");
                Set<String> seen = new HashSet<>();
                byte[] buffer = new byte[8192];
                int remaining = MAX_UNCOMPRESSED_BYTES;
                for (Enumeration<? extends ZipEntry> it = zip.entries(); it.hasMoreElements();) {
                    ZipEntry entry = it.nextElement();
                    String name = entry.getName();
                    if (!isAllowedEntryName(name) || !seen.add(name.toLowerCase(Locale.ROOT)))
                        throw new IllegalArgumentException("Invalid archive path");
                    CRC32 crc = new CRC32();
                    try (InputStream in = zip.getInputStream(entry);
                         OutputStream out = Files.newOutputStream(stage.resolve(name), StandardOpenOption.CREATE_NEW)) {
                        for (int n; (n = in.read(buffer)) != -1;) {
                            remaining -= n;
                            if (remaining < 0) throw new IllegalArgumentException("Extracted files too large");
                            crc.update(buffer, 0, n);
                            out.write(buffer, 0, n);
                        }
                    }
                    if (crc.getValue() != entry.getCrc()) throw new IllegalArgumentException("Invalid file checksum");
                }
            } catch (ZipException invalid) {
                throw new IllegalArgumentException("Invalid ZIP", invalid);
            }
            Files.delete(archive);
            if (!validIndex(stage, id) || id.equals(prepareStartup())) throw new IllegalArgumentException("Invalid Web build");
            Path target = root.resolve(id);
            deleteRecursively(target);
            return Files.move(stage, target, StandardCopyOption.ATOMIC_MOVE).toFile();
        } finally {
            deleteRecursively(stage);
        }
    }

    String prepareStartup() {
        try {
            if (Files.isRegularFile(state) && Files.size(state) <= 512) {
                String[] fields = new String(Files.readAllBytes(state), StandardCharsets.UTF_8).split("\n", -1);
                if (fields.length == 2 && fields[0].equals(apkStamp) && isHex64(fields[1]) &&
                    validIndex(root.resolve(fields[1]), fields[1])) return fields[1];
                clearActive();
            }
        } catch (IOException ignored) { /* Always allow the built-in app to boot. */ }
        return null;
    }

    File directory(String id) {
        return root.resolve(id).toFile();
    }

    void confirmActive(String id) throws IOException {
        if (!isHex64(id) || !validIndex(root.resolve(id), id)) throw new IOException("Missing bundle");
        Path tmp = Files.write(root.resolve(".next"), (apkStamp + "\n" + id).getBytes(StandardCharsets.UTF_8));
        Files.move(tmp, state, StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
    }

    void clearActive() throws IOException {
        Files.deleteIfExists(state);
    }

    void cleanupUnused(String keep) {
        File[] files = root.toFile().listFiles();
        if (files == null) return;
        for (File file : files) {
            if (!file.getName().equals(keep) && !file.toPath().equals(state)) deleteRecursively(file.toPath());
        }
    }

    static void deleteRecursively(Path path) {
        if (Files.isDirectory(path, LinkOption.NOFOLLOW_LINKS)) {
            File[] children = path.toFile().listFiles();
            if (children != null) for (File child : children) deleteRecursively(child.toPath());
        }
        try {
            Files.deleteIfExists(path);
        } catch (IOException ignored) { /* Best effort; retry on the next boot. */ }
    }
}

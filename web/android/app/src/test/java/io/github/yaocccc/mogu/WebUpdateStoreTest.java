package io.github.yaocccc.mogu;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.Base64;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;

/** Standalone JDK test; no emulator or Android dependencies. */
public final class WebUpdateStoreTest {
    private static final String A = "a".repeat(64), B = "b".repeat(64);
    private static final String BASE = "<head><meta name=\"mogu-android\" content=\"" + A + "\"></head>";
    private static final byte[] INDEX = BASE.getBytes(StandardCharsets.UTF_8);

    public static void main(String[] args) throws Exception {
        Path root = Files.createTempDirectory("mogu-update-");
        try {
            test(root);
        } finally {
            WebUpdateStore.deleteRecursively(root);
        }
    }

    private static void test(Path root) throws Exception {
        for (String invalid : new String[]{null, "", A.toUpperCase(), A.substring(1), A + "0", "g" + A.substring(1)})
            check(!WebUpdateStore.isHex64(invalid));
        for (String invalid : new String[]{null, "", "YWJjZA", "YWJj\nZA==", "YW-j", encode(new byte[(4 << 20) + 1])})
            reject(() -> WebUpdateStore.decodeBase64Zip(invalid));
        for (String name : new String[]{"favicon.svg", "THIRD_PARTY_NOTICES.txt", "assets/_vue-0.js", "assets/x-1.css"})
            check(WebUpdateStore.isAllowedEntryName(name));
        for (String name : new String[]{null, "", "../index.html", "/index.html", ".htaccess", "./index.html",
            "assets/", "assets/../../x.js", "assets/a..b.js", "assets/.hidden.js", "assets/x.js.gz", "sub/file.txt",
            "assets/sub/x.js", "assets/index.html", "assets\\evil.js", "index.html\0.txt", "ANDROID_LICENSES.txt"})
            check(!WebUpdateStore.isAllowedEntryName(name));

        WebUpdateStore store = new WebUpdateStore(root.toFile(), "apk-1");
        check(store.prepareStartup() == null);
        byte[] good = zip(INDEX, "assets/_entry-1.js", new byte[]{1, 2, 3}, 2);
        Path dir = install(store, A, good);
        check(Files.isRegularFile(dir.resolve("index.html")) && Files.size(dir.resolve("assets/_entry-1.js")) == 3);
        check(new WebUpdateStore(root.toFile(), "apk-1").prepareStartup() == null); // interrupted trial
        store.confirmActive(A);
        check(A.equals(new WebUpdateStore(root.toFile(), "apk-1").prepareStartup())); // offline

        reject(() -> store.installBundle(B, A, encode(good)));
        reject(() -> install(store, B, new byte[10]));
        reject(() -> install(store, B, Arrays.copyOf(good, good.length - 5)));
        reject(() -> install(store, B, good)); // marker mismatch
        byte[] index = BASE.replace(A, B).getBytes(StandardCharsets.UTF_8);
        for (String name : new String[]{"../evil.txt", "assets/", "assets/index.js.gz", "Index.html"})
            reject(() -> install(store, B, zip(index, name, new byte[1], 2)));
        byte[] duplicate = zip(index, "Index.html", index, 2);
        String raw = new String(duplicate, StandardCharsets.ISO_8859_1).replace("Index.html", "index.html");
        reject(() -> install(store, B, raw.getBytes(StandardCharsets.ISO_8859_1)));
        reject(() -> install(store, B, zip(index, "assets/X.js", new byte[1], 257)));
        int max = (16 << 20) - index.length;
        reject(() -> install(store, B, zip(index, "assets/X.js", new byte[max + 1], 2)));
        check(A.equals(store.prepareStartup()) && !Files.exists(root.resolve("evil.txt")));

        // Corrupted, incomplete or hosted pages never start as a local app.
        for (String bad : new String[]{"", "<head></head>", BASE.replace(A, B), BASE + BASE, BASE + "mogu-hosted",
            BASE.replace("</head>", ""), BASE.replace("<head>", "<head><!-- "), BASE.replace("<head>", "<head><title>"),
            BASE.replace("<head>", "<head><script>"), BASE.replace("<head>", "<head></head><body>")}) {
            Files.writeString(dir.resolve("index.html"), bad);
            check(store.prepareStartup() == null);
            Files.write(dir.resolve("index.html"), INDEX);
            store.confirmActive(A);
        }
        Path next = install(store, B, zip(index, "assets/X.js", new byte[1], 256));
        check(Files.isRegularFile(next.resolve("assets/f255.js")));
        next = install(store, B, zip(index, "assets/X.js", new byte[max], 2));
        check(Files.size(next.resolve("assets/X.js")) == max);
        store.clearActive();
        check(store.prepareStartup() == null);
        store.confirmActive(B);
        store.cleanupUnused(B);
        check(!Files.exists(dir) && B.equals(store.prepareStartup()));
        check(new WebUpdateStore(root.toFile(), "apk-2").prepareStartup() == null);
        store.cleanupUnused(null);
        check(!Files.exists(next));
    }

    private static Path install(WebUpdateStore store, String id, byte[] zip) throws IOException {
        return store.installBundle(id, WebUpdateStore.sha256Hex(zip), encode(zip)).toPath();
    }

    private static String encode(byte[] bytes) {
        return Base64.getEncoder().encodeToString(bytes);
    }

    private static byte[] zip(byte[] index, String name, byte[] data, int count) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (ZipOutputStream zip = new ZipOutputStream(out)) {
            for (int i = 0; i < count; i++) {
                zip.putNextEntry(new ZipEntry(i == 0 ? "index.html" : i == 1 ? name : "assets/f" + i + ".js"));
                if (i < 2) zip.write(i == 0 ? index : data);
                zip.closeEntry();
            }
        }
        return out.toByteArray();
    }

    private interface Action { void run() throws IOException; }

    private static void reject(Action action) throws IOException {
        try {
            action.run();
            throw new AssertionError("Invalid input accepted");
        } catch (IllegalArgumentException expected) {}
    }

    private static void check(boolean ok) {
        if (!ok) throw new AssertionError();
    }
}

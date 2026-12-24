package com.phonedrop.app;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;

import javax.net.ssl.HttpsURLConnection;

/** Small HTTP helpers for talking to the PhoneDrop server on the PC. */
public class Net {
    public interface Progress { void update(long done, long total); }
    public interface Cancel { boolean cancelled(); }
    /** Opens the file to send again from the start (content streams can't rewind). */
    public interface Opener { InputStream open() throws Exception; }
    /** After a dropped connection: find the PC again; returns its address, or null. */
    public interface Reconnect { String base(); void waiting(); }

    /** An answer from the PC that retrying won't change (full disk, bad request...). */
    public static class HttpError extends Exception {
        public final int code;
        public HttpError(int code, String body) { super("HTTP " + code + " " + body); this.code = code; }
    }

    /** Answers that trying again won't change. */
    static boolean isFinal(Exception e) {
        int code = e instanceof HttpError ? ((HttpError) e).code : 0;
        return code == 403 || code == 507 || code == 500;
    }

    static void skipFully(InputStream in, long n) throws java.io.IOException {
        byte[] junk = null;
        while (n > 0) {
            long k = in.skip(n);
            if (k <= 0) {
                if (junk == null) junk = new byte[64 * 1024];
                int r = in.read(junk, 0, (int) Math.min(junk.length, n));
                if (r < 0) throw new java.io.EOFException("file got shorter");
                k = r;
            }
            n -= k;
        }
    }

    /** The app that shared the file reported a wrong size; send it without announcing one. */
    public static class WrongSize extends Exception {
        WrongSize() { super("size differs from what was announced"); }
    }

    /** The file itself can't be read (not a network problem, so retrying won't help). */
    public static class Unreadable extends Exception {
        Unreadable(String name) { super("can’t read " + name); }
    }

    /** Give up after this long without any progress, however long the whole file takes. */
    static long giveUpMs = 180000;
    static long retryPauseMs = 2000;
    /** One write to the PC may take this long; then the connection counts as dropped. */
    static long stallMs = 40000;

    private static int readSource(InputStream in, byte[] buf, int max, String name) throws Unreadable {
        try {
            return in.read(buf, 0, max);
        } catch (java.io.IOException e) {
            throw new Unreadable(name);
        }
    }

    /**
     * Sends a file so that a dropped Wi-Fi connection only costs a pause: the PC keeps
     * what arrived, and the phone asks how far it got and sends the rest.
     */
    public static void uploadResumable(String base, String key, Tls.Trust t, String name, Opener opener,
                                       long size, Progress p, Cancel cancel, Reconnect rc) throws Exception {
        String rid = Tls.randomHex(16);
        String enc = java.net.URLEncoder.encode(name, "UTF-8").replace("+", "%20");
        String[] b = {base};
        long offset = 0;
        long lastProgress = System.currentTimeMillis();
        long furthest = 0; // sending the same part again and again is no progress
        boolean finished = false;
        try {
            while (true) {
                checkCancel(cancel);
                HttpURLConnection c = null;
                InputStream in = null;
                StallGuard guard = null;
                long done = offset;
                try {
                    try {
                        in = opener.open();
                        if (in == null) throw new Unreadable(name);
                        skipFully(in, offset);
                    } catch (java.io.IOException e) {
                        throw new Unreadable(name);
                    }
                    byte[] buf = new byte[256 * 1024];
                    if (offset == size && readSource(in, buf, 1, name) > 0) throw new WrongSize();
                    c = open(b[0] + "/api/upload?name=" + enc + "&rid=" + rid + "&offset=" + offset + "&total=" + size, key, t, 6000);
                    guard = new StallGuard(t.factory(), cancel);
                    ((HttpsURLConnection) c).setSSLSocketFactory(guard);
                    c.setRequestProperty("Connection", "close"); // unused ones would add up to the PC's limit
                    c.setRequestMethod("POST");
                    c.setDoOutput(true);
                    c.setRequestProperty("Content-Type", "application/octet-stream");
                    c.setFixedLengthStreamingMode(size - offset);
                    OutputStream o = c.getOutputStream();
                    long lastTick = 0;
                    while (done < size) {
                        checkCancel(cancel);
                        int n = readSource(in, buf, (int) Math.min(buf.length, size - done), name);
                        if (n <= 0) throw new WrongSize(); // shorter than announced
                        // Look one byte past the end before sending the last piece. Otherwise a file
                        // that is longer than announced would arrive cut off, and look complete.
                        if (done + n == size && readSource(in, new byte[1], 1, name) > 0) throw new WrongSize();
                        guard.write(o, buf, n);
                        done += n;
                        long now = System.currentTimeMillis();
                        if (done > furthest) { furthest = done; lastProgress = now; }
                        if (now - lastTick > 120) { lastTick = now; p.update(done, size); }
                    }
                    guard.close(o);
                    int code = c.getResponseCode();
                    String body = text(code >= 400 ? c.getErrorStream() : c.getInputStream());
                    if (code != 200 && code != 409) throw new HttpError(code, body);
                    JSONObject j = new JSONObject(body);
                    if (j.optBoolean("done")) { finished = true; p.update(size, size); return; }
                    long at = j.optLong("offset", offset);
                    if (at > offset) lastProgress = System.currentTimeMillis();
                    offset = at;
                    if (System.currentTimeMillis() - lastProgress > giveUpMs) throw new HttpError(code, body);
                } catch (java.io.IOException e) {
                    if (Tls.isWrongPc(e)) throw e;     // never send to anything but your PC
                    checkCancel(cancel);
                    // Dropped. Wait for the PC, ask how far it got, then send the rest.
                    while (true) {
                        if (System.currentTimeMillis() - lastProgress > giveUpMs) throw e;
                        if (rc != null) rc.waiting();
                        Thread.sleep(retryPauseMs);
                        checkCancel(cancel);
                        if (rc != null) { String nb = rc.base(); if (nb == null) continue; b[0] = nb; }
                        try {
                            JSONObject st = getJSON(b[0] + "/api/upload/status?rid=" + rid, key, t);
                            if (st.optBoolean("done")) { finished = true; p.update(size, size); return; }
                            long at = st.optLong("offset", 0);
                            if (at > offset) lastProgress = System.currentTimeMillis();
                            if (at < offset) furthest = at; // the PC lost it (folder deleted): starting over is progress again
                            offset = at;
                            break;
                        } catch (Exception e2) {
                            if (Tls.isWrongPc(e2)) throw e2;
                            // Removed on the PC, its disk is full, or it can't save: that's why the line broke.
                            if (isFinal(e2)) throw e2;
                        }
                    }
                } finally {
                    if (guard != null) guard.stop();
                    try { if (in != null) in.close(); } catch (Exception ignored) { }
                    if (c != null) c.disconnect();
                }
            }
        } finally {
            // Cancelled or failed: don't leave half a file on the PC.
            if (!finished) try { request(b[0] + "/api/upload/status?rid=" + rid, key, t, "DELETE", null); } catch (Exception ignored) { }
        }
    }

    private static void checkCancel(Cancel cancel) throws CancelledException {
        if (cancel != null && cancel.cancelled()) throw new CancelledException();
    }

    public static class CancelledException extends Exception { CancelledException() { super("cancelled"); } }

    private static String text(InputStream in) throws java.io.IOException {
        ByteArrayOutputStream bo = new ByteArrayOutputStream();
        if (in != null) {
            byte[] b = new byte[8192];
            int n;
            while ((n = in.read(b)) > 0) bo.write(b, 0, n);
            in.close();
        }
        return bo.toString("UTF-8");
    }

    /** Is the device at ip:port really our PC? (pinned TLS handshake must succeed) */
    public static boolean verify(String ip, int port, Tls.Trust t) {
        return ping("https://" + ip + ":" + port, t);
    }

    /** POST/DELETE for the app's page. Returns {status, body}. */
    public static Object[] request(String url, String key, Tls.Trust t, String method, String body) throws Exception {
        HttpURLConnection c = open(url, key, t, 6000);
        try {
            c.setRequestMethod(method);
            if (body != null && !body.isEmpty()) {
                c.setDoOutput(true);
                c.setRequestProperty("Content-Type", "application/json");
                byte[] b = body.getBytes("UTF-8");
                c.setFixedLengthStreamingMode(b.length);
                OutputStream o = c.getOutputStream();
                o.write(b);
                o.close();
            }
            int code = c.getResponseCode();
            return new Object[]{code, text(code >= 400 ? c.getErrorStream() : c.getInputStream())};
        } finally { c.disconnect(); }
    }

    public static HttpURLConnection open(String url, String key, Tls.Trust trust, int timeoutMs) throws Exception {
        if (!url.startsWith("https://")) throw new Exception("refusing unencrypted connection");
        HttpsURLConnection c = (HttpsURLConnection) new URL(url).openConnection();
        c.setSSLSocketFactory(trust.factory());
        c.setHostnameVerifier(Tls.PINNED_HOST);
        c.setUseCaches(false);
        c.setInstanceFollowRedirects(false); // the PC never redirects the app
        c.setConnectTimeout(timeoutMs);
        c.setReadTimeout(Math.max(timeoutMs, 30000));
        c.setRequestProperty("X-PD", "1");
        if (key != null && !key.isEmpty()) c.setRequestProperty("X-Key", key);
        return c;
    }

    public static String read(HttpURLConnection c) throws Exception {
        int code = c.getResponseCode();
        String s = text(code >= 400 ? c.getErrorStream() : c.getInputStream());
        if (code >= 400) throw new HttpError(code, s);
        return s;
    }

    public static JSONObject getJSON(String url, String key, Tls.Trust t) throws Exception {
        HttpURLConnection c = open(url, key, t, 4000);
        try { return new JSONObject(read(c)); } finally { c.disconnect(); }
    }

    public static JSONObject postJSON(String url, String key, Tls.Trust t, JSONObject body) throws Exception {
        HttpURLConnection c = open(url, key, t, 4000);
        try {
            c.setRequestMethod("POST");
            c.setDoOutput(true);
            c.setRequestProperty("Content-Type", "application/json");
            byte[] b = body.toString().getBytes("UTF-8");
            c.setFixedLengthStreamingMode(b.length);
            OutputStream o = c.getOutputStream();
            o.write(b);
            o.close();
            return new JSONObject(read(c));
        } finally { c.disconnect(); }
    }

    public static boolean ping(String base, Tls.Trust t) {
        try {
            HttpURLConnection c = open(base + "/api/ping", null, t, 2500);
            try { return read(c).startsWith("phonedrop"); } finally { c.disconnect(); }
        } catch (Exception e) {
            return false;
        }
    }

    public static void upload(String base, String key, Tls.Trust t, String name, InputStream in, long size, Progress p, Cancel cancel) throws Exception {
        String ask = Tls.randomHex(16);
        HttpURLConnection c = open(base + "/api/upload?ask=" + ask + "&name=" + java.net.URLEncoder.encode(name, "UTF-8").replace("+", "%20"), key, t, 6000);
        StallGuard guard = new StallGuard(t.factory(), cancel);
        try {
            ((HttpsURLConnection) c).setSSLSocketFactory(guard);
            c.setRequestProperty("Connection", "close"); // unused ones would add up to the PC's limit
            c.setRequestMethod("POST");
            c.setDoOutput(true);
            c.setRequestProperty("Content-Type", "application/octet-stream");
            if (size >= 0) c.setFixedLengthStreamingMode(size); else c.setChunkedStreamingMode(256 * 1024);
            OutputStream o = c.getOutputStream();
            byte[] b = new byte[256 * 1024];
            long done = 0, lastTick = 0;
            int n;
            while ((n = readSource(in, b, b.length, name)) > 0) {
                checkCancel(cancel); // disconnects below; the PC discards the partial file
                guard.write(o, b, n);
                done += n;
                long now = System.currentTimeMillis();
                if (now - lastTick > 120) { lastTick = now; p.update(done, size); }
            }
            guard.close(o);
            p.update(done, size);
            read(c);
        } catch (java.io.IOException e) {
            if (Tls.isWrongPc(e)) throw e;
            checkCancel(cancel);
            // Did the PC break it off on purpose (full disk, for example)?
            try {
                getJSON(base + "/api/upload/status?rid=" + ask, key, t);
            } catch (HttpError why) {
                if (isFinal(why)) throw why;
            } catch (Exception ignored) { }
            throw e;
        } finally {
            guard.stop();
            c.disconnect();
            try { in.close(); } catch (Exception ignored) { }
        }
    }
}

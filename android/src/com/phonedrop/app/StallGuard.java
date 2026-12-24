package com.phonedrop.app;

import java.io.IOException;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.Socket;

import javax.net.ssl.SSLSocketFactory;

/**
 * Java has no time limit for sending. If the PC falls asleep during an upload, a write can wait
 * for a quarter of an hour, and even Cancel does nothing. This closes the connection when one
 * write makes no progress for {@link Net#stallMs}, or at once when the transfer is cancelled;
 * the write then fails and the upload reconnects as after any other interruption.
 */
class StallGuard extends SSLSocketFactory implements Runnable {
    private final SSLSocketFactory real;
    private final Net.Cancel cancel;
    private volatile Socket raw;
    private volatile long writingSince; // 0 = not writing: reading the file may take its time
    private volatile boolean over;

    StallGuard(SSLSocketFactory real, Net.Cancel cancel) {
        this.real = real;
        this.cancel = cancel;
        Thread t = new Thread(this, "upload guard");
        t.setDaemon(true);
        t.start();
    }

    void write(OutputStream o, byte[] b, int n) throws IOException {
        writingSince = System.currentTimeMillis();
        try { o.write(b, 0, n); } finally { writingSince = 0; }
    }

    void close(OutputStream o) throws IOException {
        writingSince = System.currentTimeMillis();
        try { o.close(); } finally { writingSince = 0; }
    }

    void stop() { over = true; }

    @Override
    public void run() {
        while (!over) {
            try { Thread.sleep(250); } catch (InterruptedException e) { return; }
            long since = writingSince;
            if (since == 0) continue;
            if (System.currentTimeMillis() - since > Net.stallMs || (cancel != null && cancel.cancelled())) {
                // The plain connection below TLS: closing TLS itself could wait for the stuck write.
                Socket s = raw;
                if (s != null) try { s.close(); } catch (IOException ignored) { }
            }
        }
    }

    @Override
    public Socket createSocket(Socket s, String host, int port, boolean autoClose) throws IOException {
        raw = s;
        return real.createSocket(s, host, port, autoClose);
    }

    @Override public String[] getDefaultCipherSuites() { return real.getDefaultCipherSuites(); }
    @Override public String[] getSupportedCipherSuites() { return real.getSupportedCipherSuites(); }

    // Not used for web connections, which open the plain connection first.
    @Override public Socket createSocket(String h, int p) throws IOException { return real.createSocket(h, p); }
    @Override public Socket createSocket(String h, int p, InetAddress l, int lp) throws IOException { return real.createSocket(h, p, l, lp); }
    @Override public Socket createSocket(InetAddress h, int p) throws IOException { return real.createSocket(h, p); }
    @Override public Socket createSocket(InetAddress h, int p, InetAddress l, int lp) throws IOException { return real.createSocket(h, p, l, lp); }
}

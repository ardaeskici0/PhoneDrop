package com.phonedrop.app;

import android.content.Context;
import android.net.wifi.WifiManager;
import android.os.Handler;
import android.os.Looper;

import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetSocketAddress;

/** Listens for the "PHONEDROP1 <pcid> <port> <name>" beacon the PC broadcasts on Wi-Fi. */
public class Finder {
    public interface Listener {
        void found(String ip, int port, String pcid, String name);
    }

    private Run run;
    private WifiManager.MulticastLock lock;
    private final Handler main = new Handler(Looper.getMainLooper());

    public synchronized void start(Context ctx, Listener l) {
        if (run != null) return;
        try {
            WifiManager wm = (WifiManager) ctx.getApplicationContext().getSystemService(Context.WIFI_SERVICE);
            if (wm != null) {
                lock = wm.createMulticastLock("phonedrop");
                lock.setReferenceCounted(false);
                lock.acquire();
            }
        } catch (Exception ignored) { }
        run = new Run(l);
        new Thread(run, "finder").start();
    }

    public synchronized void stop() {
        if (run != null) run.stop();
        run = null;
        try { if (lock != null && lock.isHeld()) lock.release(); } catch (Exception ignored) { }
    }

    /** One listening period. Stopping and starting again never shares a socket between threads. */
    private class Run implements Runnable {
        private final Listener l;
        private volatile boolean running = true;
        private volatile DatagramSocket sock;

        Run(Listener l) { this.l = l; }

        void stop() {
            running = false;
            DatagramSocket s = sock;
            if (s != null) s.close();
        }

        public void run() {
            byte[] buf = new byte[512];
            while (running) {
                try {
                    if (sock == null || sock.isClosed()) {
                        DatagramSocket s = new DatagramSocket(null);
                        s.setReuseAddress(true);
                        s.setBroadcast(true);
                        s.setSoTimeout(1000);
                        s.bind(new InetSocketAddress(8766));
                        sock = s;
                    }
                    DatagramPacket pk = new DatagramPacket(buf, buf.length);
                    sock.receive(pk);
                    handle(new String(pk.getData(), 0, pk.getLength(), "UTF-8"), pk.getAddress().getHostAddress());
                } catch (java.net.SocketTimeoutException t) {
                    // keep listening
                } catch (Exception e) {
                    DatagramSocket s = sock;
                    if (s != null) s.close();
                    if (running) try { Thread.sleep(1000); } catch (InterruptedException ignored) { }
                }
            }
            DatagramSocket s = sock;
            if (s != null) s.close();
        }

        /** Anyone on the Wi-Fi can send packets here: validate everything, ignore junk. */
        private void handle(String msg, final String ip) {
            String[] parts = msg.split(" ", 4);
            if (parts.length < 3 || !parts[0].equals("PHONEDROP1") || !parts[1].matches("[0-9a-f]{12}")
                    || !parts[2].matches("[0-9]{1,5}")) return;
            final int port = Integer.parseInt(parts[2]);
            if (port < 1 || port > 65535) return;
            final String id = parts[1];
            String n = parts.length > 3 ? parts[3].replaceAll("[\\p{Cntrl}]", "").trim() : "";
            if (n.length() > 40) n = n.substring(0, 40);
            final String name = n.isEmpty() ? "PC" : n;
            main.post(new Runnable() {
                public void run() { if (running) l.found(ip, port, id, name); }
            });
        }
    }
}

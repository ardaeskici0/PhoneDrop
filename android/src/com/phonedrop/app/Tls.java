package com.phonedrop.app;

import java.security.MessageDigest;
import java.security.SecureRandom;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;

import javax.net.ssl.HostnameVerifier;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSession;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

/**
 * Certificate pinning: the app trusts exactly one certificate, the one your PC
 * made for itself. While linking (before a pin exists) it remembers the first
 * certificate it sees, and the 6-digit code lets you confirm it is really your PC.
 */
public class Tls {

    /** The other side showed a different certificate than your PC's. */
    public static class WrongCertificate extends CertificateException {
        WrongCertificate(String m) { super(m); }
    }

    /** A check while linking failed (someone may be in between). */
    public static class LinkCheckFailed extends Exception {
        LinkCheckFailed(String m) { super(m); }
    }

    /**
     * Is this error proof that the device answering isn't your PC? An SSLException alone isn't:
     * Android also reports a dropped Wi-Fi connection as one ("I/O error during system call,
     * Software caused connection abort").
     */
    public static boolean isWrongPc(Throwable e) {
        for (int i = 0; e != null && i < 10; i++, e = e.getCause()) {
            if (e instanceof WrongCertificate || e instanceof LinkCheckFailed) return true;
        }
        return false;
    }

    public static class Trust implements X509TrustManager {
        private volatile String pin;
        private final boolean learnFirst;
        private SSLSocketFactory factory;

        public Trust(String pin, boolean learnFirst) {
            this.pin = pin == null || pin.isEmpty() ? null : pin;
            this.learnFirst = learnFirst;
        }

        public String pin() { return pin; }

        @Override
        public void checkServerTrusted(X509Certificate[] chain, String authType) throws CertificateException {
            if (chain == null || chain.length == 0) throw new CertificateException("no certificate");
            String fp = sha256(chain[0].getEncoded());
            synchronized (this) {
                if (pin == null && learnFirst) { pin = fp; return; }
            }
            if (pin == null || !pin.equals(fp)) throw new WrongCertificate("certificate is not your PC's");
        }

        @Override
        public void checkClientTrusted(X509Certificate[] chain, String authType) throws CertificateException {
            throw new CertificateException("not used");
        }

        @Override
        public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }

        public synchronized SSLSocketFactory factory() throws Exception {
            if (factory == null) {
                SSLContext ctx = SSLContext.getInstance("TLS");
                ctx.init(null, new TrustManager[]{this}, new SecureRandom());
                factory = ctx.getSocketFactory();
            }
            return factory;
        }
    }

    /** The PC is reached by IP address, which can change; the pinned certificate is what proves identity. */
    public static final HostnameVerifier PINNED_HOST = new HostnameVerifier() {
        public boolean verify(String host, SSLSession s) { return true; }
    };

    public static String sha256(byte[] data) {
        try {
            byte[] h = MessageDigest.getInstance("SHA-256").digest(data);
            StringBuilder sb = new StringBuilder();
            for (byte b : h) sb.append(String.format("%02x", b & 0xff));
            return sb.toString();
        } catch (Exception e) {
            return "";
        }
    }

    /** PC's commitment to its nonce, sent before it sees ours. */
    public static String commit(String fp, String pcNonce) {
        try {
            return sha256(("phonedrop-commit:" + fp + ":" + pcNonce).getBytes("UTF-8"));
        } catch (Exception e) {
            return "";
        }
    }

    public static String randomHex(int bytes) {
        byte[] b = new byte[bytes];
        new SecureRandom().nextBytes(b);
        StringBuilder sb = new StringBuilder();
        for (byte x : b) sb.append(String.format("%02x", x & 0xff));
        return sb.toString();
    }

    /** Same 6-digit code the PC shows: SHA-256("phonedrop-sas:" + fp + ":" + phoneNonce + ":" + pcNonce). */
    public static String code(String fp, String phoneNonce, String pcNonce) {
        try {
            byte[] h = MessageDigest.getInstance("SHA-256").digest(("phonedrop-sas:" + fp + ":" + phoneNonce + ":" + pcNonce).getBytes("UTF-8"));
            long n = (((long) (h[0] & 0xff) << 24) | ((h[1] & 0xff) << 16) | ((h[2] & 0xff) << 8) | (h[3] & 0xff)) % 1000000L;
            return String.format(java.util.Locale.ROOT, "%03d %03d", n / 1000, n % 1000);
        } catch (Exception e) {
            return "??? ???";
        }
    }
}

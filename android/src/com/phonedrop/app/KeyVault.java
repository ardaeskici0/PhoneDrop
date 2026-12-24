package com.phonedrop.app;

import java.security.KeyStore;

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/**
 * Encrypts the pairing key before it is saved, with an AES-256-GCM key that lives in the
 * phone's Android Keystore (hardware-backed on most phones) and can't be copied out.
 * If that key is ever lost (rare, some phones after a system update), decrypting fails
 * and the app simply asks you to link again.
 */
public class KeyVault {
    static final String ALIAS = "phonedrop-pairing-key";
    static final String PREFIX = "v1:";

    /** Swappable so the format can be tested off-device. */
    interface KeySource { SecretKey get() throws Exception; }

    static KeySource source = new KeySource() {
        public SecretKey get() throws Exception { return keystoreKey(); }
    };

    private static synchronized SecretKey keystoreKey() throws Exception {
        KeyStore ks = KeyStore.getInstance("AndroidKeyStore");
        ks.load(null);
        if (ks.containsAlias(ALIAS)) {
            KeyStore.Entry e = ks.getEntry(ALIAS, null);
            if (e instanceof KeyStore.SecretKeyEntry) return ((KeyStore.SecretKeyEntry) e).getSecretKey();
            ks.deleteEntry(ALIAS);
        }
        KeyGenerator kg = KeyGenerator.getInstance("AES", "AndroidKeyStore");
        kg.init(new android.security.keystore.KeyGenParameterSpec.Builder(ALIAS,
                android.security.keystore.KeyProperties.PURPOSE_ENCRYPT | android.security.keystore.KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(android.security.keystore.KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(android.security.keystore.KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build());
        return kg.generateKey();
    }

    /** "v1:" + hex(iv) + ":" + hex(ciphertext+tag) */
    public static String seal(String plain) throws Exception {
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.ENCRYPT_MODE, source.get());
        byte[] ct = c.doFinal(plain.getBytes("UTF-8"));
        return PREFIX + hex(c.getIV()) + ":" + hex(ct);
    }

    public static String open(String sealed) throws Exception {
        if (sealed == null || !sealed.startsWith(PREFIX)) throw new Exception("not sealed");
        String[] parts = sealed.substring(PREFIX.length()).split(":");
        if (parts.length != 2) throw new Exception("bad format");
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.DECRYPT_MODE, source.get(), new GCMParameterSpec(128, unhex(parts[0])));
        return new String(c.doFinal(unhex(parts[1])), "UTF-8");
    }

    static String hex(byte[] b) {
        StringBuilder sb = new StringBuilder(b.length * 2);
        for (byte x : b) sb.append(String.format("%02x", x & 0xff));
        return sb.toString();
    }

    static byte[] unhex(String s) {
        if (s.length() % 2 != 0) throw new IllegalArgumentException("odd hex");
        byte[] out = new byte[s.length() / 2];
        for (int i = 0; i < out.length; i++) out[i] = (byte) Integer.parseInt(s.substring(2 * i, 2 * i + 2), 16);
        return out;
    }
}

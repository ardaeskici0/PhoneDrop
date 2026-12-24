package com.phonedrop.app;

import android.content.Context;
import android.content.SharedPreferences;

import java.security.MessageDigest;

/** Remembers which PC this phone is linked to. */
public class Store {
    private final SharedPreferences p;

    public Store(Context c) {
        p = c.getApplicationContext().getSharedPreferences("phonedrop", Context.MODE_PRIVATE);
    }

    /** Linked = we have the key AND the PC's certificate fingerprint (v1.2+). */
    public boolean paired() { return !key().isEmpty() && !host().isEmpty() && !fp().isEmpty(); }
    public String fp() { return p.getString("fp", ""); }
    public Tls.Trust trust() { return new Tls.Trust(fp(), false); }
    public String host() { return p.getString("host", ""); }
    public int port() { return p.getInt("port", 8765); }
    /**
     * The pairing key, stored encrypted ("key_enc", see KeyVault). Older versions saved it
     * in plain text ("key"); that is converted the first time it's read. Decrypting uses the
     * Android Keystore, so the result is kept in memory for the life of the app process.
     */
    private static volatile String cachedKey;
    private static volatile boolean keyLost;

    public String key() {
        String k = cachedKey;
        if (k != null) return k;
        synchronized (Store.class) {
            if (cachedKey != null) return cachedKey;
            String sealed = p.getString("key_enc", "");
            String legacy = p.getString("key", "");
            if (!sealed.isEmpty()) {
                for (int i = 0; i < 3 && cachedKey == null; i++) {
                    try {
                        cachedKey = KeyVault.open(sealed);
                    } catch (Exception e) {
                        // Usually passes (Keystore busy right after a restart), so try again.
                        try { Thread.sleep(150); } catch (InterruptedException ignored) { }
                    }
                }
                if (cachedKey == null) {
                    // The Keystore key is gone (rare). Nothing else is lost: just link again.
                    // The stored value stays until then, in case it can be read next time.
                    keyLost = true;
                    cachedKey = "";
                }
            } else if (!legacy.isEmpty()) {
                cachedKey = legacy;
                try {
                    p.edit().putString("key_enc", KeyVault.seal(legacy)).remove("key").apply(); // migrate
                } catch (Exception ignored) { } // Keystore unavailable: keep working as before
            } else {
                cachedKey = "";
            }
            return cachedKey;
        }
    }

    /** True once if the stored key couldn't be decrypted, so the app can explain why it asks to link again. */
    public static boolean takeKeyLost() {
        boolean l = keyLost;
        keyLost = false;
        return l;
    }
    public String pcid() { return p.getString("pcid", ""); }
    public String pcName() { return p.getString("pcname", "your PC"); }

    public String base() { return "https://" + host() + ":" + port(); }

    /** @param own false if all phones of this PC share the key (PhoneDrop 2.1 and older on the PC) */
    public void save(String host, int port, String key, boolean own, String pcid, String pcName, String fp) {
        SharedPreferences.Editor e = p.edit()
                .putString("host", host).putInt("port", port)
                .putString("pcid", pcid.isEmpty() ? pcidFor(key) : pcid).putString("fp", fp);
        putKey(e, key, own);
        if (pcName != null && !pcName.isEmpty()) e.putString("pcname", pcName);
        e.apply();
    }

    private void putKey(SharedPreferences.Editor e, String key, boolean own) {
        try {
            e.putString("key_enc", KeyVault.seal(key)).remove("key");
        } catch (Exception ex) {
            e.putString("key", key).remove("key_enc"); // Keystore unavailable on this phone: plain, as before
        }
        e.putBoolean("own", own);
        synchronized (Store.class) { cachedKey = key; }
    }

    /** Does this phone have a key of its own? (Until 2.1 all phones shared one.) */
    public boolean ownKey() { return p.getBoolean("own", false); }

    /** Swaps the shared key for this phone's own, unless it was linked anew in the meantime. */
    public synchronized void swapKey(String old, String key) {
        if (!old.equals(key())) return;
        SharedPreferences.Editor e = p.edit();
        putKey(e, key, true);
        e.apply();
    }

    /** A random number that stays the same, so linking again replaces this phone's entry on the PC. */
    public String phoneId() {
        String id = p.getString("phoneid", "");
        if (id.isEmpty()) {
            id = Tls.randomHex(16);
            p.edit().putString("phoneid", id).apply();
        }
        return id;
    }

    /** What the PC calls this phone, and its number. */
    public org.json.JSONObject introduce() throws org.json.JSONException {
        String m = android.os.Build.MANUFACTURER == null ? "" : android.os.Build.MANUFACTURER;
        if (!m.isEmpty()) m = m.substring(0, 1).toUpperCase(java.util.Locale.ROOT) + m.substring(1);
        String model = android.os.Build.MODEL == null ? "" : android.os.Build.MODEL;
        String name = (m + " " + model).trim();
        return new org.json.JSONObject().put("name", name.isEmpty() ? "Android phone" : name).put("phone", phoneId());
    }

    /** True the first time only. */
    public boolean firstTime(String what) {
        if (p.getBoolean(what, false)) return false;
        p.edit().putBoolean(what, true).apply();
        return true;
    }

    public void setAddress(String host, int port) {
        p.edit().putString("host", host).putInt("port", port).apply();
    }

    public void setPcName(String n) { if (n != null && !n.isEmpty()) p.edit().putString("pcname", n).apply(); }

    /** Folder the user picked for downloads (a document-tree URI), or "" for Downloads/PhoneDrop. */
    public String tree() { return p.getString("tree", ""); }
    public void setTree(String t) { p.edit().putString("tree", t == null ? "" : t).apply(); }

    /** Forget the PC but keep what belongs to this phone. */
    public void forget() {
        String t = tree(), id = phoneId();
        boolean asked = p.getBoolean("asked_notify", false);
        p.edit().clear().putString("tree", t).putString("phoneid", id).putBoolean("asked_notify", asked).apply();
        synchronized (Store.class) { cachedKey = null; }
    }

    public static String pcidFor(String key) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            byte[] h = md.digest(("phonedrop:" + key).getBytes("UTF-8"));
            StringBuilder sb = new StringBuilder();
            for (byte b : h) sb.append(String.format("%02x", b & 0xff));
            return sb.substring(0, 12);
        } catch (Exception e) {
            return "";
        }
    }
}

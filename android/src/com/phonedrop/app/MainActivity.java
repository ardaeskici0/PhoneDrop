package com.phonedrop.app;

import android.Manifest;
import android.app.Activity;
import android.content.ContentValues;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.MediaScannerConnection;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.provider.DocumentsContract;
import android.webkit.JavascriptInterface;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.net.http.SslError;
import android.webkit.SslErrorHandler;
import android.webkit.WebResourceResponse;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.io.ByteArrayInputStream;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

public class MainActivity extends Activity {
    private static final int REQ_FILES = 1;
    private static final int REQ_TREE = 3;

    private Store store;
    private FrameLayout root;
    private WebView web;
    private final Finder finder = new Finder();
    private final Handler main = new Handler(Looper.getMainLooper());
    private String mode = "";            // pair | web | offline
    private LinearLayout foundList;
    private final Set<String> foundKeys = new HashSet<String>();
    private volatile int pairRun;         // changes when a linking attempt ends or is cancelled
    private volatile boolean verifying;
    private volatile boolean visible;

    /** Opens PhoneDrop the way its icon does: as it was left, not on top of or instead of a running transfer. */
    static Intent icon(android.content.Context c) {
        return new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
                .setClass(c, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
    }

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (!isTaskRoot() && Intent.ACTION_MAIN.equals(getIntent().getAction())) {
            finish(); // PhoneDrop is already open below: show that, with any transfer still running in it
            return;
        }
        Ui.lightBars(this);
        store = new Store(this);
        root = new FrameLayout(this);
        root.setBackgroundColor(Ui.BG);
        setContentView(root);
        route();
    }

    private void route() {
        if (store.paired()) showWeb(); else showPairing();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (web != null) web.onResume();
        finder.start(this, new Finder.Listener() {
            public void found(String ip, int port, String pcid, String name) { onFound(ip, port, pcid, name); }
        });
    }

    @Override
    protected void onStart() { super.onStart(); visible = true; }

    @Override
    protected void onStop() { super.onStop(); visible = false; } // downloads go on

    @Override
    protected void onPause() {
        super.onPause();
        finder.stop();
        if (web != null) web.onPause(); // the page stops asking the PC for news in the background
    }

    @Override
    protected void onDestroy() {
        pairRun++;
        clearScreen();
        super.onDestroy();
    }

    /** Empties the screen. An old page must be destroyed, or it keeps running unseen. */
    private void clearScreen() {
        if (root == null) return;
        root.removeAllViews();
        if (web != null) { web.destroy(); web = null; }
        foundList = null;
    }

    /** A PC announced itself on the Wi-Fi. */
    private void onFound(String ip, int port, String pcid, String name) {
        if (store.paired()) {
            if (pcid.equals(store.pcid())) {
                final boolean moved = !ip.equals(store.host()) || port != store.port();
                if (!moved && !mode.equals("offline")) return;
                final String fip = ip; final int fport = port; final String fname = name;
                if (verifying) return;
                verifying = true;
                new Thread(new Runnable() { public void run() {
                    // Beacons aren't authenticated: anyone could send one. Only move if the
                    // device at that address passes the pinned certificate check.
                    final boolean ok = Net.verify(fip, fport, store.trust());
                    main.post(new Runnable() { public void run() {
                        verifying = false;
                        if (!ok || !alive()) return;
                        store.setAddress(fip, fport);
                        store.setPcName(fname);
                        if (mode.equals("offline") || (moved && mode.equals("web"))) showWeb();
                    } });
                } }).start();
            }
            return;
        }
        if (!mode.equals("pair") || foundList == null) return;
        String k = ip + ":" + port;
        if (foundKeys.contains(k) || foundKeys.size() >= 8) return;
        foundKeys.add(k);
        final String fip = ip; final int fport = port; final String fname = name;
        Button btn = Ui.pcRow(this, name, ip);
        btn.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) { requestPair(fip, fport, fname); }
        });
        foundList.addView(btn, Ui.lp(this, 10));
    }

    // ---------------------------------------------------------------- pairing screen

    private void showPairing() {
        if (Store.takeKeyLost()) {
            Toast.makeText(this, "Please link to your PC again.", Toast.LENGTH_LONG).show();
        }
        mode = "pair";
        foundKeys.clear();
        clearScreen();

        ScrollView sv = new ScrollView(this);
        sv.setFillViewport(true);
        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        int pad = Ui.dp(this, 24);
        col.setPadding(pad, Ui.dp(this, 28), pad, pad);
        sv.addView(col);
        root.addView(sv);

        col.addView(Ui.art(this, R.drawable.art_link, 230), Ui.lp(this, 0));
        TextView h = Ui.text(this, "Link this phone to your PC", 30, Ui.INK, true);
        h.setGravity(Gravity.CENTER);
        col.addView(h, Ui.lp(this, 22));
        TextView sub = Ui.text(this, "Open PhoneDrop on your PC, on the same Wi‑Fi.", 15, Ui.MUTED, false);
        sub.setGravity(Gravity.CENTER);
        col.addView(sub, Ui.lp(this, 10));

        LinearLayout searching = new LinearLayout(this);
        searching.setGravity(Gravity.CENTER_VERTICAL);
        ProgressBar pb = new ProgressBar(this);
        pb.setIndeterminateTintList(android.content.res.ColorStateList.valueOf(Ui.ACCENT_DEEP));
        searching.addView(pb, new LinearLayout.LayoutParams(Ui.dp(this, 20), Ui.dp(this, 20)));
        TextView st = Ui.text(this, "Looking for your PC", 14, Ui.INK, false);
        st.setTypeface(Ui.semi(this));
        st.setPadding(Ui.dp(this, 10), 0, 0, 0);
        searching.addView(st);
        col.addView(searching, Ui.lp(this, 28));

        foundList = new LinearLayout(this);
        foundList.setOrientation(LinearLayout.VERTICAL);
        col.addView(foundList, Ui.lp(this, 4));

        View spacer = new View(this);
        col.addView(spacer, new LinearLayout.LayoutParams(1, 0, 1f));
        Button manual = Ui.button(this, "Type the address", false);
        manual.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) { askAddress(); }
        });
        col.addView(manual, Ui.lp(this, 28));
    }

    private void askAddress() {
        final EditText et = Ui.field(this, "192.168.1.5:8765");
        final Ui.Sheet sh = new Ui.Sheet(this)
                .title("PC address")
                .body("Shown in PhoneDrop on your PC.");
        sh.col.addView(et, 3, Ui.lp(this, 14));
        sh.button("Cancel", false, null).button("Link", true, new Runnable() { public void run() {
            String s = et.getText().toString().trim();
            s = s.replace("https://", "").replace("http://", "");
            if (s.indexOf('/') >= 0) s = s.substring(0, s.indexOf('/'));
            String host = s; int port = 8765;
            int c = s.lastIndexOf(':');
            if (c > 0) {
                host = s.substring(0, c);
                try { port = Integer.parseInt(s.substring(c + 1)); } catch (Exception ignored) { }
            }
            if (!host.isEmpty()) requestPair(host, port, host);
        } }).show();
    }

    private void requestPair(final String ip, final int port, final String name) {
        final int me = ++pairRun; // a new attempt ends any earlier one
        final Runnable cancel = new Runnable() { public void run() { if (pairRun == me) pairRun++; } };
        final Ui.Sheet pd = new Ui.Sheet(this)
                .title("Linking to " + name)
                .body("Connecting…")
                .progress(-1)
                .cancelable(true, cancel)
                .button("Cancel", false, cancel)
                .show();
        new Thread(new Runnable() {
            public void run() {
                final String base = "https://" + ip + ":" + port;
                // Remember the first certificate we see; the code below proves it is the PC's.
                final Tls.Trust trust = new Tls.Trust(null, true);
                try {
                    JSONObject r = Net.postJSON(base + "/api/pair/request", null, trust, store.introduce());
                    final String id = r.getString("id");
                    final String host = r.optString("host", name);
                    // Commit-reveal: the PC committed to its nonce before seeing ours.
                    final String commit = r.getString("commit");
                    final String phoneNonce = Tls.randomHex(16);
                    JSONObject nb = new JSONObject();
                    nb.put("nonce", phoneNonce);
                    JSONObject rv = Net.postJSON(base + "/api/pair/nonce?id=" + java.net.URLEncoder.encode(id, "UTF-8"), null, trust, nb);
                    final String pcNonce = rv.getString("reveal");
                    if (!Tls.commit(trust.pin(), pcNonce).equals(commit)) throw new Tls.LinkCheckFailed("commitment mismatch");
                    final String code = Tls.code(trust.pin(), phoneNonce, pcNonce);
                    main.post(new Runnable() { public void run() {
                        if (!alive()) return;
                        pd.title("Check the code").code(code)
                          .body("Click Allow on " + host + " if it shows the same code.");
                    } });
                    long until = System.currentTimeMillis() + 150000;
                    while (pairRun == me && System.currentTimeMillis() < until) {
                        Thread.sleep(1000);
                        JSONObject s;
                        try {
                            s = Net.getJSON(base + "/api/pair/status?id=" + java.net.URLEncoder.encode(id, "UTF-8"), null, trust);
                        } catch (java.io.IOException e) {
                            if (Tls.isWrongPc(e)) throw e;
                            continue; // one lost answer shouldn't end the linking
                        }
                        if (pairRun != me) return;
                        String status = s.getString("status");
                        if (status.equals("allowed")) {
                            if (!s.optString("fp").equals(trust.pin())) throw new Tls.LinkCheckFailed("certificate mismatch");
                            store.save(ip, port, s.getString("key"), s.optBoolean("own"), s.optString("pcid"), s.optString("host", host), trust.pin());
                            main.post(new Runnable() { public void run() {
                                if (!alive()) return;
                                pd.dismiss();
                                Toast.makeText(MainActivity.this, "Connected!", Toast.LENGTH_SHORT).show();
                                showWeb();
                            } });
                            return;
                        }
                        if (!status.equals("pending") && !status.equals("committed")) break;
                    }
                    main.post(new Runnable() { public void run() {
                        if (!alive() || pairRun != me) return;
                        pd.dismiss();
                        Toast.makeText(MainActivity.this, "Not allowed on the PC", Toast.LENGTH_LONG).show();
                    } });
                } catch (final Exception e) {
                    final boolean security = Tls.isWrongPc(e);
                    final boolean busy = e instanceof Net.HttpError && ((Net.HttpError) e).code == 429;
                    main.post(new Runnable() { public void run() {
                        if (!alive() || pairRun != me) return;
                        pd.dismiss();
                        if (security) {
                            new Ui.Sheet(MainActivity.this)
                                    .title("Security check failed")
                                    .body("Nothing was linked. Try again on your own Wi‑Fi.")
                                    .button("OK", true, null).show();
                            return;
                        }
                        new Ui.Sheet(MainActivity.this)
                                .title(busy ? "Too many tries" : "Couldn’t reach the PC")
                                .body(busy ? "Wait a minute, then try again." : "Check that PhoneDrop is open on the PC and you’re on the same Wi‑Fi.")
                                .button("OK", true, null).show();
                    } });
                }
            }
        }).start();
    }

    // ---------------------------------------------------------------- main web screen

    /** The page's address. ".invalid" names never exist, so the WebView itself can't reach any
     *  network: every request is answered by shouldInterceptRequest over pinned TLS,
     *  and the secret key never enters the WebView. */
    static final String PAGE_HOST = "phonedrop.invalid";

    private void showWeb() {
        mode = "web";
        clearScreen();
        web = new WebView(this);
        web.setBackgroundColor(Ui.BG);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setGeolocationEnabled(false);
        s.setSaveFormData(false);
        s.setUserAgentString(s.getUserAgentString() + " PhoneDropApp/2");
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, String url) {
                Uri u = Uri.parse(url);
                if (PAGE_HOST.equals(u.getHost())) return false;
                // links inside shared notes open in the normal browser
                if ("https".equals(u.getScheme()) || "http".equals(u.getScheme())) {
                    try { startActivity(new Intent(Intent.ACTION_VIEW, u)); } catch (Exception ignored) { }
                }
                return true;
            }

            @Override
            public WebResourceResponse shouldInterceptRequest(WebView v, WebResourceRequest req) {
                return intercept(req);
            }

            @Override
            public void onReceivedSslError(WebView v, SslErrorHandler h, SslError err) {
                h.cancel(); // the WebView never makes its own connections; refuse anything unexpected
            }
        });
        web.addJavascriptInterface(new Bridge(), "PhoneDropApp");
        root.addView(web, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        web.loadUrl("https://" + PAGE_HOST + "/");
        if (!store.ownKey()) swapSharedKey();
        if (Build.VERSION.SDK_INT >= 33 && store.firstTime("asked_notify"))
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 4);
    }

    /** Until 2.1 all phones shared one key. Get this phone its own, so the PC can remove each one. */
    private void swapSharedKey() {
        new Thread(new Runnable() { public void run() {
            try {
                String old = store.key();
                JSONObject r = Net.postJSON(store.base() + "/api/key/renew", old, store.trust(), store.introduce());
                store.swapKey(old, r.getString("key"));
            } catch (Exception ignored) { } // an older PhoneDrop on the PC, or not reachable: next time
        } }).start();
    }

    private WebResourceResponse simple(int code, String reason) {
        return new WebResourceResponse("text/plain", "utf-8", code, reason, new HashMap<String, String>(),
                new ByteArrayInputStream(new byte[0]));
    }

    /** Runs on a WebView background thread. */
    private WebResourceResponse intercept(WebResourceRequest req) {
        Uri u = req.getUrl();
        boolean mainFrame = req.isForMainFrame();
        if (!PAGE_HOST.equals(u.getHost())) return simple(403, "Blocked");
        if (!"GET".equalsIgnoreCase(req.getMethod())) return simple(405, "Use the app bridge");
        String path = (u.getEncodedPath() == null ? "/" : u.getEncodedPath())
                + (u.getEncodedQuery() == null ? "" : "?" + u.getEncodedQuery());
        try {
            final String key = store.key();
            HttpURLConnection c = Net.open(store.base() + path, key, store.trust(), 6000);
            int code = c.getResponseCode();
            if (code == 403 && (mainFrame || path.startsWith("/api/state"))) {
                // This phone was removed on the PC (or PhoneDrop's settings were deleted there): link again.
                c.disconnect();
                main.post(new Runnable() { public void run() {
                    // The key may just have been swapped, or the screen changed already.
                    if (!alive() || !store.paired() || !key.equals(store.key())) return;
                    store.forget();
                    showPairing();
                    Toast.makeText(MainActivity.this, "Please link to your PC again.", Toast.LENGTH_LONG).show();
                } });
                return simple(403, "Not linked");
            }
            String ct = c.getContentType();
            String mime = "application/octet-stream", charset = null;
            if (ct != null) {
                String[] parts = ct.split(";");
                mime = parts[0].trim();
                for (String p : parts) {
                    p = p.trim();
                    if (p.toLowerCase(java.util.Locale.ROOT).startsWith("charset=")) charset = p.substring(8);
                }
            }
            InputStream raw = code >= 400 ? c.getErrorStream() : c.getInputStream();
            if (raw == null) raw = new ByteArrayInputStream(new byte[0]);
            final HttpURLConnection conn = c;
            InputStream in = new java.io.FilterInputStream(raw) {
                @Override public void close() throws java.io.IOException {
                    try { super.close(); } finally { conn.disconnect(); }
                }
            };
            Map<String, String> h = new HashMap<String, String>();
            h.put("Cache-Control", "no-store");
            h.put("X-Content-Type-Options", "nosniff");
            String csp = c.getHeaderField("Content-Security-Policy");
            if (csp != null) h.put("Content-Security-Policy", csp);
            String reason = c.getResponseMessage();
            if (reason == null || reason.isEmpty()) reason = code < 400 ? "OK" : "Error";
            if (code >= 300 && code < 400) { code = 502; reason = "Unexpected redirect"; }
            return new WebResourceResponse(mime, charset, code, reason, h, in);
        } catch (Exception e) {
            if (Tls.isWrongPc(e)) {
                main.post(new Runnable() { public void run() { if (alive()) showSecurityWarning(); } });
                return simple(502, "Not your PC");
            }
            if (mainFrame) main.post(new Runnable() { public void run() { if (alive()) showOffline(); } });
            return simple(504, "PC not reachable");
        }
    }

    private void showOffline() {
        if (mode.equals("offline") || mode.equals("security")) return;
        mode = "offline";
        clearScreen();
        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        col.setGravity(Gravity.CENTER);
        int pad = Ui.dp(this, 28);
        col.setPadding(pad, pad, pad, pad);
        root.addView(col, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        col.addView(Ui.art(this, R.drawable.art_link, 200), Ui.lp(this, 0));
        TextView t = Ui.text(this, "Can’t reach " + store.pcName(), 26, Ui.INK, true);
        t.setGravity(Gravity.CENTER);
        col.addView(t, Ui.lp(this, 20));
        TextView m = Ui.text(this, "Open PhoneDrop on the PC and use the same Wi‑Fi. This reconnects by itself.", 15, Ui.MUTED, false);
        m.setGravity(Gravity.CENTER);
        col.addView(m, Ui.lp(this, 12));
        Button retry = Ui.button(this, "Try again", true);
        retry.setOnClickListener(new View.OnClickListener() { public void onClick(View v) { showWeb(); } });
        col.addView(retry, Ui.lp(this, 28));
        Button forget = Ui.button(this, "Link a different PC", false);
        forget.setOnClickListener(new View.OnClickListener() { public void onClick(View v) { store.forget(); showPairing(); } });
        col.addView(forget, Ui.lp(this, 10));
    }

    /** Lets the PhoneDrop page ask the app to change the download folder. */
    private class Bridge {
        /** POST/DELETE to /api/... ; result comes back through window.pdCallback(id, status, text). */
        @JavascriptInterface
        public void call(final int id, final String method, final String path, final String body) {
            if (!("POST".equals(method) || "DELETE".equals(method)) || path == null || !path.startsWith("/api/")) {
                answer(id, 400, "not allowed");
                return;
            }
            new Thread(new Runnable() { public void run() {
                try {
                    Object[] r = Net.request(store.base() + path, store.key(), store.trust(), method, body);
                    answer(id, (Integer) r[0], (String) r[1]);
                } catch (Exception e) {
                    answer(id, 504, "PC not reachable");
                    if (Tls.isWrongPc(e)) main.post(new Runnable() { public void run() { if (alive()) showSecurityWarning(); } });
                }
            } }).start();
        }

        @JavascriptInterface
        public void pickFiles() {
            main.post(new Runnable() { public void run() {
                Intent i = new Intent(Intent.ACTION_GET_CONTENT);
                i.addCategory(Intent.CATEGORY_OPENABLE);
                i.setType("*/*");
                i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                try { startActivityForResult(Intent.createChooser(i, "Choose files"), REQ_FILES); } catch (Exception ignored) { }
            } });
        }

        @JavascriptInterface
        public void download(final String name) {
            if (name == null || name.isEmpty()) return;
            main.post(new Runnable() { public void run() {
                java.util.List<String> one = new ArrayList<String>();
                one.add(name);
                downloadFiles(one);
            } });
        }

        @JavascriptInterface
        public void downloadMany(final String json) {
            final java.util.List<String> names = new ArrayList<String>();
            try {
                org.json.JSONArray a = new org.json.JSONArray(json);
                for (int i = 0; i < a.length() && i < 200; i++) names.add(a.getString(i));
            } catch (Exception ignored) { return; }
            main.post(new Runnable() { public void run() { downloadFiles(names); } });
        }

        /** Text the user copied on this phone (read only when they tap "Send clipboard"). */
        @JavascriptInterface
        public String clipboard() {
            final String[] out = {""};
            final java.util.concurrent.CountDownLatch done = new java.util.concurrent.CountDownLatch(1);
            main.post(new Runnable() { public void run() {
                try {
                    android.content.ClipboardManager cm = (android.content.ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
                    if (cm != null && cm.hasPrimaryClip() && cm.getPrimaryClip().getItemCount() > 0) {
                        CharSequence t = cm.getPrimaryClip().getItemAt(0).coerceToText(MainActivity.this);
                        if (t != null) out[0] = t.toString();
                    }
                } catch (Exception ignored) { }
                done.countDown();
            } });
            try { done.await(2, java.util.concurrent.TimeUnit.SECONDS); } catch (InterruptedException ignored) { }
            return out[0];
        }

        @JavascriptInterface
        public String folderName() { return currentFolderName(); }

        @JavascriptInterface
        public void chooseFolder() {
            main.post(new Runnable() { public void run() {
                Intent i = new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE);
                i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_GRANT_WRITE_URI_PERMISSION
                        | Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION);
                try { startActivityForResult(i, REQ_TREE); } catch (Exception e) {
                    Toast.makeText(MainActivity.this, "This phone can’t pick folders", Toast.LENGTH_LONG).show();
                }
            } });
        }

        @JavascriptInterface
        public void resetFolder() {
            store.setTree("");
            main.post(new Runnable() { public void run() { folderChanged(); } });
        }
    }

    private void answer(final int id, final int status, final String text) {
        main.post(new Runnable() { public void run() {
            if (web != null && alive()) web.evaluateJavascript("window.pdCallback && pdCallback(" + id + "," + status + "," + JSONObject.quote(text) + ")", null);
        } });
    }

    private boolean alive() { return !isFinishing() && !isDestroyed(); }

    private String currentFolderName() {
        String t = store.tree();
        if (t.isEmpty()) return "Downloads › PhoneDrop";
        try {
            String id = DocumentsContract.getTreeDocumentId(Uri.parse(t)); // e.g. "primary:Documents/Phone"
            int c = id.indexOf(':');
            String path = c >= 0 ? id.substring(c + 1) : id;
            String vol = c >= 0 ? id.substring(0, c) : "";
            if (path.isEmpty()) path = vol.equals("primary") ? "Phone storage" : "SD card";
            else if (!vol.equals("primary") && !vol.isEmpty()) path = "SD card › " + path;
            return path.replace("/", " › ");
        } catch (Exception e) {
            return "Chosen folder";
        }
    }

    private void folderChanged() {
        if (web != null) web.evaluateJavascript("window.pdFolderChanged && pdFolderChanged()", null);
    }

    private void showSecurityWarning() {
        if (mode.equals("security")) return;
        mode = "security";
        clearScreen();
        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        col.setGravity(Gravity.CENTER);
        int pad = Ui.dp(this, 28);
        col.setPadding(pad, pad, pad, pad);
        root.addView(col, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        TextView t = Ui.text(this, "This isn’t your PC", 24, Ui.INK, true);
        t.setGravity(Gravity.CENTER);
        col.addView(t);
        TextView m = Ui.text(this, "Its security certificate doesn’t match " + store.pcName() + ", so nothing was sent. If you reinstalled PhoneDrop on the PC, link again.", 15, Ui.MUTED, false);
        m.setGravity(Gravity.CENTER);
        col.addView(m, Ui.lp(this, 12));
        Button retry = Ui.button(this, "Try again", true);
        retry.setOnClickListener(new View.OnClickListener() { public void onClick(View v) { showWeb(); } });
        col.addView(retry, Ui.lp(this, 28));
        Button relink = Ui.button(this, "Link again", false);
        relink.setOnClickListener(new View.OnClickListener() { public void onClick(View v) { store.forget(); showPairing(); } });
        col.addView(relink, Ui.lp(this, 10));
    }

    @Override
    protected void onActivityResult(int req, int res, Intent data) {
        if (req == REQ_TREE) {
            if (res == RESULT_OK && data != null && data.getData() != null) {
                Uri t = data.getData();
                try {
                    getContentResolver().takePersistableUriPermission(t,
                            Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_GRANT_WRITE_URI_PERMISSION);
                    store.setTree(t.toString());
                    Toast.makeText(this, "Folder changed", Toast.LENGTH_SHORT).show();
                } catch (Exception e) {
                    Toast.makeText(this, "Can’t use that folder. Pick another one.", Toast.LENGTH_LONG).show();
                }
                folderChanged();
            }
            return;
        }
        if (req == REQ_FILES) {
            if (res == RESULT_OK && data != null) {
                ArrayList<Uri> uris = new ArrayList<Uri>();
                if (data.getClipData() != null) {
                    for (int i = 0; i < data.getClipData().getItemCount(); i++) uris.add(data.getClipData().getItemAt(i).getUri());
                } else if (data.getData() != null) uris.add(data.getData());
                if (!uris.isEmpty()) {
                    Intent send = new Intent(this, InternalSendActivity.class);
                    send.setAction(Intent.ACTION_SEND_MULTIPLE);
                    send.setType("*/*");
                    send.putParcelableArrayListExtra(Intent.EXTRA_STREAM, uris);
                    send.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    startActivity(send);
                }
            }
            return;
        }
        super.onActivityResult(req, res, data);
    }

    @Override
    public void onBackPressed() {
        if (web != null && web.canGoBack()) web.goBack(); else super.onBackPressed();
    }

    // ---------------------------------------------------------------- downloads

    /** Interface for progress while saving one file. */
    private interface SaveProgress { void update(long done, long total); void waiting(); boolean cancelled(); }

    /** Something wrong on the phone's side (storage full, folder gone): retrying won't help. */
    private static class SaveError extends Exception { SaveError(String m) { super(m); } }

    static String cleanName(String nm) {
        nm = ShareActivity.straight(nm).replace('/', '_').replace('\\', '_').replaceAll("[\\p{Cntrl}]", "_").trim();
        if (nm.isEmpty() || nm.equals(".") || nm.equals("..")) nm = "file";
        return nm;
    }

    private static String mimeFor(String name) {
        String ext = name.lastIndexOf('.') > 0 ? name.substring(name.lastIndexOf('.') + 1).toLowerCase(java.util.Locale.ROOT) : "";
        String m = android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext);
        return m != null ? m : "application/octet-stream";
    }

    private boolean needStoragePermission() {
        if (store.tree().isEmpty() && Build.VERSION.SDK_INT < 29 && checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.WRITE_EXTERNAL_STORAGE}, 2);
            Toast.makeText(this, "Allow storage access, then tap Download again", Toast.LENGTH_LONG).show();
            return true;
        }
        return false;
    }

    /**
     * Saves one shared file from the PC. If the Wi‑Fi drops, it waits, finds the PC again
     * and continues from the byte it reached (HTTP Range). It gives up after 3 minutes
     * without any progress, however long the whole file takes.
     * Runs on a background thread; returns where the file was saved.
     */
    private Uri saveOne(String fileName, SaveProgress pr) throws Exception {
        final String name = cleanName(fileName);
        final String mime = mimeFor(name);
        String path = "/f/" + java.net.URLEncoder.encode(fileName, "UTF-8").replace("+", "%20") + "?dl=1";
        Uri saved = null;
        boolean viaStore = false;
        File file = null;
        OutputStream out = null;
        try {
            Uri tree = store.tree().isEmpty() ? null : Uri.parse(store.tree());
            if (tree != null) {
                Uri parent = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree));
                saved = DocumentsContract.createDocument(getContentResolver(), parent, mime, name);
                if (saved == null) throw new Exception("the chosen folder isn’t available. Tap Change folder to pick it again.");
                out = getContentResolver().openOutputStream(saved);
            } else if (Build.VERSION.SDK_INT >= 29) {
                viaStore = true;
                ContentValues cv = new ContentValues();
                cv.put("_display_name", name);
                cv.put("mime_type", mime);
                cv.put("relative_path", Environment.DIRECTORY_DOWNLOADS + "/PhoneDrop");
                cv.put("is_pending", 1);
                saved = getContentResolver().insert(Uri.parse("content://media/external/downloads"), cv);
                if (saved == null) throw new Exception("couldn’t create the file in Downloads (is the phone full?)");
                out = getContentResolver().openOutputStream(saved);
            } else {
                File dir = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "PhoneDrop");
                dir.mkdirs();
                file = new File(dir, name);
                String stem = name.lastIndexOf('.') > 0 ? name.substring(0, name.lastIndexOf('.')) : name;
                String dotExt = name.lastIndexOf('.') > 0 ? name.substring(name.lastIndexOf('.')) : "";
                for (int k = 1; file.exists(); k++) file = new File(dir, stem + " (" + k + ")" + dotExt);
                out = new FileOutputStream(file);
            }

            if (out == null) throw new SaveError("couldn’t write to the chosen folder");

            long done = 0, total = -1;
            String version = null; // Last-Modified: the rest must come from the same file
            long lastProgress = System.currentTimeMillis();
            byte[] b = new byte[256 * 1024];
            while (true) {
                if (pr.cancelled()) throw new Net.CancelledException();
                HttpURLConnection c = null;
                try {
                    c = Net.open(store.base() + path, store.key(), store.trust(), 6000);
                    if (done > 0) c.setRequestProperty("Range", "bytes=" + done + "-");
                    int code = c.getResponseCode();
                    if (code != 200 && code != 206) throw new Net.HttpError(code, "");
                    String v = c.getHeaderField("Last-Modified");
                    if (done == 0) {
                        version = v;
                        try { total = Long.parseLong(c.getHeaderField("Content-Length")); } catch (Exception ignored) { }
                    } else if (code != 206 || (version != null && !version.equals(v))) {
                        throw new SaveError("the file changed on the PC. Download it again.");
                    }
                    InputStream in = c.getInputStream();
                    long tick = 0;
                    int n;
                    while ((n = in.read(b)) > 0) {
                        if (pr.cancelled()) throw new Net.CancelledException();
                        try {
                            out.write(b, 0, n);
                        } catch (java.io.IOException e) {
                            throw new SaveError("couldn’t save it. Is the phone’s storage full?");
                        }
                        done += n;
                        lastProgress = System.currentTimeMillis();
                        if (lastProgress - tick > 120) { tick = lastProgress; pr.update(done, total); }
                    }
                    in.close();
                    if (total < 0 || done >= total) break;
                    throw new java.io.EOFException("connection closed early");
                } catch (Net.HttpError e) {
                    throw new SaveError(e.code == 404 || e.code == 416 ? "the file is no longer on the PC"
                            : e.code == 403 ? "your PC no longer knows this phone. Link it again." : "HTTP " + e.code);
                } catch (java.io.IOException e) {
                    if (Tls.isWrongPc(e)) throw e;
                    if (System.currentTimeMillis() - lastProgress > 180000) throw new SaveError("lost the connection to the PC");
                    pr.waiting();
                    Thread.sleep(2000);
                } finally {
                    if (c != null) c.disconnect();
                }
            }
            try {
                out.close();
            } catch (java.io.IOException e) {
                throw new SaveError("couldn’t save it. Is the phone’s storage full?");
            }
            out = null;
            if (viaStore) {
                ContentValues cv = new ContentValues();
                cv.put("is_pending", 0);
                getContentResolver().update(saved, cv, null, null);
            } else if (file != null) {
                MediaScannerConnection.scanFile(MainActivity.this, new String[]{file.getAbsolutePath()}, null, null);
            }
            return saved != null ? saved : (file != null ? Uri.fromFile(file) : null);
        } catch (Exception e) {
            try { if (out != null) out.close(); } catch (Exception ignored) { }
            if (saved != null) try {
                if (viaStore) getContentResolver().delete(saved, null, null);
                else DocumentsContract.deleteDocument(getContentResolver(), saved);
            } catch (Exception ignored) { }
            if (file != null) file.delete();
            if (e instanceof SecurityException) throw new Exception("no permission for the chosen folder. Tap Change folder to pick it again.");
            throw e;
        }
    }

    private void keepScreenOff() { getWindow().clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON); }

    /** Download one or several files, with one progress sheet. */
    private void downloadFiles(final java.util.List<String> names) {
        if (names.isEmpty() || needStoragePermission()) return;
        final int count = names.size();
        final Ui.Sheet pd = new Ui.Sheet(this).title(count == 1 ? "Downloading" : "Downloading 1 of " + count)
                .body(names.get(0)).progress(0).cancelable(false, null);
        final java.util.concurrent.atomic.AtomicBoolean stop = new java.util.concurrent.atomic.AtomicBoolean(false);
        pd.button("Cancel", false, new Runnable() { public void run() { stop.set(true); } }).show();
        final TransferService.Job job = new TransferService.Job("Downloading from " + store.pcName(), names.get(0), false,
                new Runnable() { public void run() { stop.set(true); pd.dismiss(); } });
        TransferService.begin(this, job);
        // With the screen off, Android would pause the app in the middle of a big file.
        getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        new Thread(new Runnable() {
            public void run() {
                Uri last = null;
                int ok = 0;
                String err = null;
                for (int i = 0; i < count && !stop.get(); i++) {
                    final int idx = i;
                    final String nm = names.get(i);
                    final String label = count == 1 ? nm : "(" + (i + 1) + "/" + count + ") " + nm;
                    main.post(new Runnable() { public void run() {
                        if (!alive()) return;
                        pd.title(count == 1 ? "Downloading" : "Downloading " + (idx + 1) + " of " + count).body(nm).progress(0);
                    } });
                    try {
                        last = saveOne(nm, new SaveProgress() {
                            public void update(long done, long total) {
                                final int pm = total > 0 ? (int) (done * 1000 / total) : -1;
                                TransferService.update(job, label, pm < 0 ? -1 : (idx * 1000 + pm) / count);
                                main.post(new Runnable() { public void run() { if (alive()) { pd.body(nm); pd.progress(pm); } } });
                            }
                            public void waiting() {
                                TransferService.update(job, label + "  reconnecting…", -1);
                                main.post(new Runnable() { public void run() { if (alive()) pd.body(nm + "\nReconnecting…"); } });
                            }
                            public boolean cancelled() { return stop.get() || !alive(); }
                        });
                        ok++;
                    } catch (Net.CancelledException e) {
                        break;
                    } catch (Exception e) {
                        err = nm + ": " + e.getMessage();
                        if (Tls.isWrongPc(e)) {
                            TransferService.end(MainActivity.this, job, visible ? null : "Download stopped", "The device answering isn’t your PC.");
                            main.post(new Runnable() { public void run() { if (alive()) { keepScreenOff(); pd.dismiss(); showSecurityWarning(); } } });
                            return;
                        }
                    }
                }
                final Uri fLast = last;
                final int fOk = ok;
                final String fErr = err;
                TransferService.end(MainActivity.this, job, visible || stop.get() || !alive() ? null
                        : ok == 0 ? "Download failed" : ok == 1 ? "Saved" : "Saved " + ok + " files",
                        err != null ? "Not saved: " + err : count == 1 ? names.get(0) : currentFolderName());
                main.post(new Runnable() { public void run() {
                    if (!alive()) return;
                    keepScreenOff();
                    pd.dismiss();
                    if (fOk == 0 && stop.get()) return; // cancelled before anything was saved
                    if (fOk == 0) {
                        new Ui.Sheet(MainActivity.this).title("Download failed").body(fErr == null ? "" : fErr).button("OK", true, null).show();
                        return;
                    }
                    Ui.Sheet done = new Ui.Sheet(MainActivity.this)
                            .title(fOk == 1 ? "Saved" : "Saved " + fOk + " files")
                            .body((count == 1 ? names.get(0) + "\n" : "") + currentFolderName()
                                    + (fErr != null ? "\n\nNot saved: " + fErr : ""));
                    if (count == 1 && fLast != null && "content".equals(fLast.getScheme())) {
                        done.button("OK", false, null).button("Open", true, new Runnable() { public void run() {
                            Intent i = new Intent(Intent.ACTION_VIEW);
                            i.setDataAndType(fLast, mimeFor(cleanName(names.get(0))));
                            i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                            try { startActivity(i); } catch (Exception e) {
                                Toast.makeText(MainActivity.this, "No app can open this file", Toast.LENGTH_SHORT).show();
                            }
                        } });
                    } else {
                        done.button("OK", true, null);
                    }
                    done.show();
                } });
            }
        }).start();
    }
}

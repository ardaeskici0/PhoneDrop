package com.phonedrop.app;

import android.app.Activity;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.OpenableColumns;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.InputStream;
import java.util.ArrayList;
import java.util.List;

/**
 * "Share → PhoneDrop" from any app. Because any app on the phone can open this screen,
 * it first shows what is about to be sent and waits for you to tap Send.
 * PhoneDrop's own file picker uses {@link InternalSendActivity}, which other apps can't
 * open, and skips the question because you just chose the files yourself.
 */
public class ShareActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private TextView title, status;
    private ProgressBar bar;
    private Button done, send;
    private volatile boolean cancelled;
    private volatile boolean started;
    private volatile int sentCount;
    private volatile boolean visible;
    private volatile String result;       // how it ended, for the notification
    private TransferService.Job job;

    /** Overridden by InternalSendActivity. */
    protected boolean confirmFirst() { return true; }

    static class Item {
        Uri uri; String name; long size;
    }

    @Override
    protected void onStart() { super.onStart(); visible = true; }

    @Override
    protected void onStop() { super.onStop(); visible = false; } // the transfer goes on

    @Override
    protected void onDestroy() {
        cancelled = true; // stop any upload still running
        super.onDestroy();
    }

    @Override
    protected void onCreate(final Bundle b) {
        super.onCreate(b);
        final Store store = new Store(this);
        if (!store.paired()) {
            Toast.makeText(this, "Open PhoneDrop once to connect to your PC", Toast.LENGTH_LONG).show();
            startActivity(MainActivity.icon(this));
            finish();
            return;
        }

        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        int p = Ui.dp(this, 24);
        col.setPadding(p, p, p, Ui.dp(this, 16));
        col.setMinimumWidth(Ui.dp(this, 300));
        title = Ui.text(this, "Sending to " + store.pcName(), 22, Ui.INK, true);
        col.addView(title);
        status = Ui.text(this, "Getting ready…", 15, Ui.MUTED, false);
        status.setMaxLines(8); // the buttons below must stay on the screen
        status.setEllipsize(android.text.TextUtils.TruncateAt.END);
        col.addView(status, Ui.lp(this, 10));
        bar = Ui.progress(this);
        col.addView(bar, Ui.lp(this, 14));
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        done = Ui.button(this, "Cancel", false);
        done.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) { cancelled = true; finish(); }
        });
        send = Ui.button(this, "Send", true);
        send.setVisibility(View.GONE);
        LinearLayout.LayoutParams half = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        LinearLayout.LayoutParams half2 = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        half2.leftMargin = Ui.dp(this, 10);
        row.addView(done, half);
        row.addView(send, half2);
        col.addView(row, Ui.lp(this, 20));
        col.addView(Ui.art(this, R.drawable.art_drop, 120), 0, Ui.lp(this, 0));
        ((LinearLayout.LayoutParams) title.getLayoutParams()).topMargin = Ui.dp(this, 16);
        setContentView(col);
        getWindow().setBackgroundDrawable(Ui.shape(android.graphics.Color.WHITE, 28, this, 0, 0));
        setFinishOnTouchOutside(false);

        final List<Uri> uris = new ArrayList<Uri>();
        String text = null;
        try {
            text = readIntent(getIntent(), uris);
        } catch (RuntimeException e) {
            uris.clear(); // whatever the other app put in there, it can't be read
        }
        if (uris.isEmpty() && (text == null || text.trim().isEmpty())) {
            Toast.makeText(this, "Nothing to send", Toast.LENGTH_SHORT).show();
            finish();
            return;
        }
        final String fText = text;
        new Thread(new Runnable() {
            public void run() {
                final List<Item> items = describe(uris);
                // b != null: Android closed this screen and opened it again. Ask, don't send twice.
                if (!confirmFirst() && b == null) { startSend(store, items, fText); return; }
                main.post(new Runnable() { public void run() {
                    if (isFinishing() || isDestroyed()) return;
                    showConfirm(store, items, fText);
                } });
            }
        }).start();
    }

    /** Collects the shared files, or returns the shared text. Other apps can put anything in here. */
    private String readIntent(Intent in, List<Uri> uris) {
        List<Object> found = new ArrayList<Object>();
        if (Intent.ACTION_SEND.equals(in.getAction())) {
            found.add(in.<android.os.Parcelable>getParcelableExtra(Intent.EXTRA_STREAM));
        } else if (Intent.ACTION_SEND_MULTIPLE.equals(in.getAction())) {
            List<?> list = in.<android.os.Parcelable>getParcelableArrayListExtra(Intent.EXTRA_STREAM);
            if (list != null) found.addAll(list);
        }
        for (Object o : found) if (o instanceof Uri && allowed((Uri) o)) uris.add((Uri) o);
        if (!uris.isEmpty() || !Intent.ACTION_SEND.equals(in.getAction())) return null;
        CharSequence t = in.getCharSequenceExtra(Intent.EXTRA_TEXT); // not always a String: bold text isn't
        return t == null ? null : t.toString();
    }

    /** Removes characters that turn text around: "photo<U+202E>gpj.exe" would look like "photoexe.jpg". */
    static String straight(String s) {
        return s.replaceAll("[\\u200e\\u200f\\u061c\\u202a-\\u202e\\u2066-\\u2069]+", "");
    }

    /** A name for the screen: one line, and nothing that turns text around. */
    static String shown(String name) {
        String s = straight(name).replaceAll("[\\p{Cntrl}]+", " ").trim();
        return s.length() <= 80 ? s : s.substring(0, 50) + "…" + s.substring(s.length() - 25);
    }

    /**
     * Other apps choose what is shared here. Without this check, one could point at PhoneDrop's
     * own private files, which PhoneDrop is of course able to read.
     */
    private boolean allowed(Uri u) {
        if (u == null) return false;
        if ("content".equals(u.getScheme())) return true;
        if (!"file".equals(u.getScheme()) || u.getPath() == null) return false;
        try {
            String path = new java.io.File(u.getPath()).getCanonicalPath();
            return path.startsWith("/storage/") || path.startsWith("/sdcard/");
        } catch (java.io.IOException e) {
            return false;
        }
    }

    /** Names and sizes, read once (also used for the free-space check). */
    private List<Item> describe(List<Uri> uris) {
        List<Item> out = new ArrayList<Item>();
        for (Uri u : uris) {
            Item it = new Item();
            it.uri = u; it.name = "file"; it.size = -1;
            Cursor c = null;
            try {
                c = getContentResolver().query(u, null, null, null, null);
                if (c != null && c.moveToFirst()) {
                    int ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                    int si = c.getColumnIndex(OpenableColumns.SIZE);
                    if (ni >= 0 && c.getString(ni) != null) it.name = c.getString(ni);
                    // Some apps report 0 when they don't know the size: treat that as unknown.
                    if (si >= 0 && !c.isNull(si) && c.getLong(si) > 0) it.size = c.getLong(si);
                }
            } catch (Exception ignored) {
            } finally { if (c != null) c.close(); }
            if ("file".equals(it.name) && u.getLastPathSegment() != null) it.name = u.getLastPathSegment();
            out.add(it);
        }
        return out;
    }

    static String human(long b) {
        if (b < 0) return "?";
        if (b >= 1L << 30) return String.format(java.util.Locale.ROOT, "%.1f GB", b / (double) (1L << 30));
        if (b >= 1L << 20) return String.format(java.util.Locale.ROOT, "%.1f MB", b / (double) (1L << 20));
        if (b >= 1L << 10) return (b >> 10) + " KB";
        return b + " B";
    }

    private void showConfirm(final Store store, final List<Item> items, final String text) {
        title.setText("Send to " + store.pcName() + "?");
        bar.setVisibility(View.GONE);
        StringBuilder sb = new StringBuilder();
        if (text != null) {
            String t = straight(text.trim()).replaceAll("\\s*\\n\\s*", "\n");
            sb.append("Text: “").append(t.length() > 160 ? t.substring(0, 160) + "…" : t).append("”");
        } else {
            long total = 0; boolean unknown = false;
            for (Item it : items) { if (it.size < 0) unknown = true; else total += it.size; }
            if (items.size() == 1) {
                sb.append(shown(items.get(0).name));
                if (items.get(0).size >= 0) sb.append("\n").append(human(items.get(0).size));
            } else {
                sb.append(items.size()).append(" files");
                if (total > 0) sb.append(", ").append(unknown ? "at least " : "").append(human(total));
                for (int i = 0; i < Math.min(3, items.size()); i++) sb.append("\n• ").append(shown(items.get(i).name));
                if (items.size() > 3) sb.append("\n• and ").append(items.size() - 3).append(" more");
            }
        }
        status.setText(sb.toString());
        send.setVisibility(View.VISIBLE);
        send.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) {
                send.setVisibility(View.GONE);
                bar.setVisibility(View.VISIBLE);
                title.setText("Sending to " + store.pcName());
                status.setText("Connecting…");
                new Thread(new Runnable() { public void run() { startSend(store, items, text); } }).start();
            }
        });
    }

    private void startSend(Store store, List<Item> items, String text) {
        if (started || cancelled) return; // one tap, one send
        started = true;
        main.post(new Runnable() { public void run() {
            // With the screen off, Android would pause the app in the middle of a big file.
            getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        } });
        final String what = text != null ? "Text" : items.size() == 1 ? shown(items.get(0).name) : items.size() + " files";
        job = new TransferService.Job("Sending to " + store.pcName(), what, true, new Runnable() {
            public void run() { cancelled = true; finish(); }
        });
        TransferService.begin(this, job);
        try {
            send(store, items, text);
        } finally {
            boolean tell = result != null && !visible && !cancelled;
            boolean ok = "".equals(result);
            TransferService.end(this, job, !tell ? null : ok ? "Sent to " + store.pcName() : "Not sent", ok ? what : result);
        }
    }

    private void ui(final String s, final int progress) {
        TransferService.update(job, s, progress);
        main.post(new Runnable() { public void run() {
            if (isFinishing() || isDestroyed()) return;
            if (s != null) status.setText(s);
            if (progress >= 0) bar.setProgress(progress);
        } });
    }

    /** Make sure we can reach the PC; if its address changed, find it on the Wi-Fi. */
    private boolean reach(final Store store) {
        if (Net.ping(store.base(), store.trust())) return true;
        ui("Looking for " + store.pcName() + " on the Wi‑Fi…", -1);
        final Object lock = new Object();
        final boolean[] found = {false};
        final java.util.concurrent.atomic.AtomicBoolean checking = new java.util.concurrent.atomic.AtomicBoolean(false);
        final Finder f = new Finder();
        main.post(new Runnable() { public void run() {
            f.start(ShareActivity.this, new Finder.Listener() {
                public void found(final String ip, final int port, String pcid, final String name) {
                    if (!pcid.equals(store.pcid()) || !checking.compareAndSet(false, true)) return;
                    new Thread(new Runnable() { public void run() {
                        try {
                        // Beacons can be faked: only use the address if it proves to be our PC.
                        if (!Net.verify(ip, port, store.trust())) return;
                        store.setAddress(ip, port);
                        store.setPcName(name);
                        synchronized (lock) { found[0] = true; lock.notifyAll(); }
                        } finally { checking.set(false); }
                    } }).start();
                }
            });
        } });
        synchronized (lock) {
            try { if (!found[0]) lock.wait(7000); } catch (InterruptedException ignored) { }
        }
        f.stop();
        return found[0] && Net.ping(store.base(), store.trust());
    }

    private void send(Store store, List<Item> items, String text) {
        if (!reach(store)) {
            finishWith("Can’t reach " + store.pcName() + ". Open PhoneDrop on the PC and use the same Wi‑Fi.", false);
            return;
        }
        try {
            if (text != null) {
                if (text.getBytes("UTF-8").length > 64 * 1024) {
                    finishWith("That text is too long. Share it as a file instead.", false);
                    return;
                }
                ui("Sending text…", 300);
                JSONObject o = new JSONObject();
                o.put("text", text);
                Net.postJSON(store.base() + "/api/note", store.key(), store.trust(), o);
                finishWith("Text sent ✓", true);
                return;
            }
            // Does the PC have room? (It always keeps a safety margin free.)
            long total = 0;
            for (Item it : items) if (it.size > 0) total += it.size;
            try {
                JSONObject sp = Net.getJSON(store.base() + "/api/space", store.key(), store.trust());
                long free = sp.optLong("free", -1), floor = sp.optLong("floor", 0);
                if (free >= 0 && free - total < floor) {
                    finishWith(diskFull(free, floor), false);
                    return;
                }
            } catch (Exception e) {
                if (Tls.isWrongPc(e)) throw e;
                // otherwise carry on: the PC itself still refuses files that don't fit
            }
            int i = 0;
            for (Item it : items) {
                if (cancelled) return;
                i++;
                Uri u = it.uri;
                String name = it.name;
                long size = it.size;
                final String label = (items.size() > 1 ? "(" + i + "/" + items.size() + ") " : "") + shown(name);
                final int idx = i - 1, count = items.size();
                ui(label, idx * 1000 / count);
                Net.Progress prog = new Net.Progress() {
                    public void update(long d, long t) {
                        int part = t > 0 ? (int) (d * 1000 / t) : 500;
                        ui(label + (t > 0 ? "  " + (d * 100 / t) + "%" : ""), (idx * 1000 + part) / count);
                    }
                };
                Net.Cancel stop = new Net.Cancel() { public boolean cancelled() { return cancelled; } };
                boolean sent = false;
                if (size >= 0) {
                    final Uri fu = u;
                    final Store fstore = store;
                    try {
                        Net.uploadResumable(store.base(), store.key(), store.trust(), name, new Net.Opener() {
                            public InputStream open() throws Exception { return getContentResolver().openInputStream(fu); }
                        }, size, prog, stop, new Net.Reconnect() {
                            public void waiting() { ui(label + "  reconnecting…", -1); }
                            public String base() { return reach(fstore) ? fstore.base() : null; }
                        });
                        sent = true;
                    } catch (Net.WrongSize e) { /* send it below instead */ }
                }
                if (!sent) {
                    // Size unknown, or not what the other app said: send until the file ends.
                    // This can't resume, but it always arrives complete.
                    InputStream is = getContentResolver().openInputStream(u);
                    if (is == null) throw new Exception("can’t open " + name);
                    Net.upload(store.base(), store.key(), store.trust(), name, is, -1, prog, stop);
                }
                sentCount++;
            }
            finishWith(items.size() == 1 ? "Sent ✓" : items.size() + " files sent ✓", true);
        } catch (Exception e) {
            if (cancelled) return;
            String some = sentCount > 0 ? "Sent " + sentCount + " of " + items.size() + ". " : "";
            if (Tls.isWrongPc(e))
                finishWith(some + "Stopped: the device answering isn’t your PC.", false);
            else if (e instanceof Net.HttpError && ((Net.HttpError) e).code == 507)
                finishWith(some + "Not enough free space on your PC.", false);
            else if (e instanceof Net.HttpError && ((Net.HttpError) e).code == 500)
                finishWith(some + "Your PC can’t save files in its PhoneDrop folder. Check the folder on the PC.", false);
            else if (e instanceof Net.HttpError && ((Net.HttpError) e).code == 403)
                finishWith(some + "Your PC no longer knows this phone. Open PhoneDrop and link again.", false);
            else if (e instanceof java.io.IOException)
                finishWith(some + "Lost the connection to " + store.pcName() + ". Check the Wi‑Fi and send again.", false);
            else finishWith(some + "Sending failed: " + e.getMessage(), false);
        }
    }

    private static String diskFull(long free, long floor) {
        return "Not enough free space on your PC (" + human(free) + " free).";
    }

    private void finishWith(final String msg, final boolean ok) {
        result = ok ? "" : msg;
        main.post(new Runnable() { public void run() {
            if (isFinishing() || isDestroyed()) return;
            getWindow().clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            status.setText(msg);
            send.setVisibility(View.GONE);
            if (ok) {
                bar.setVisibility(View.VISIBLE);
                bar.setProgress(1000);
                title.setText("Done");
                done.setText("OK");
                main.postDelayed(new Runnable() { public void run() { if (!isFinishing()) finish(); } }, 1400);
            } else {
                bar.setVisibility(View.GONE);
                title.setText("Not sent");
                done.setText("Close");
            }
        } });
    }
}

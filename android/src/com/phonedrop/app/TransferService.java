package com.phonedrop.app;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;

import java.util.ArrayList;
import java.util.List;

/**
 * Keeps Android from pausing PhoneDrop during a transfer when you switch to another app or
 * the screen goes off, and shows the progress as a notification with a Cancel button.
 * The transfer itself runs in the screen that started it. Everything here runs on the main thread.
 */
public class TransferService extends Service {
    /** One running transfer. */
    static class Job {
        final Runnable cancel;
        final boolean sending;
        String title, text;
        int permille = -1;
        Job(String title, String text, boolean sending, Runnable cancel) {
            this.title = title; this.text = text; this.sending = sending; this.cancel = cancel;
        }
    }

    private static final String CANCEL = "com.phonedrop.app.CANCEL";
    private static final int ONGOING = 1;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final List<Job> jobs = new ArrayList<Job>();
    private static TransferService live;
    private static int resultId = 10;

    private PowerManager.WakeLock cpu;
    private WifiManager.WifiLock wifi;
    private long shownAt;

    static void begin(Context c, final Job j) {
        final Context app = c.getApplicationContext();
        MAIN.post(new Runnable() { public void run() {
            jobs.add(j);
            Intent i = new Intent(app, TransferService.class);
            try {
                if (Build.VERSION.SDK_INT >= 26) app.startForegroundService(i); else app.startService(i);
            } catch (RuntimeException e) {
                // Not allowed right now: the transfer still runs while PhoneDrop stays open.
            }
        } });
    }

    static void update(final Job j, final String text, final int permille) {
        MAIN.post(new Runnable() { public void run() {
            if (text != null) j.text = text;
            if (permille >= 0) j.permille = permille;
            // Android drops notifications that change more than a few times a second.
            if (live != null && jobs.contains(j) && System.currentTimeMillis() - live.shownAt > 700) live.show();
        } });
    }

    /** @param result title of a notification that stays, or null for none */
    static void end(Context c, final Job j, final String result, final String text) {
        final Context app = c.getApplicationContext();
        MAIN.post(new Runnable() { public void run() {
            jobs.remove(j);
            if (live != null) {
                if (jobs.isEmpty()) live.finish(); else live.show();
            } // else: onStartCommand is still to come, and stops by itself
            if (result == null) return;
            Notification.Builder b = builder(app, "done", "Finished transfers", 3)
                    .setSmallIcon(j.sending ? android.R.drawable.stat_sys_upload_done : android.R.drawable.stat_sys_download_done)
                    .setContentTitle(result).setContentText(text).setAutoCancel(true)
                    .setStyle(new Notification.BigTextStyle().bigText(text));
            manager(app).notify(++resultId, b.build());
        } });
    }

    private static NotificationManager manager(Context c) {
        return (NotificationManager) c.getSystemService(NOTIFICATION_SERVICE);
    }

    private static Notification.Builder builder(Context c, String channel, String name, int importance) {
        Notification.Builder b;
        if (Build.VERSION.SDK_INT >= 26) {
            manager(c).createNotificationChannel(new NotificationChannel(channel, name, importance));
            b = new Notification.Builder(c, channel);
        } else {
            b = new Notification.Builder(c);
        }
        return b.setColor(Ui.ACCENT_DEEP)
                .setContentIntent(PendingIntent.getActivity(c, 0, MainActivity.icon(c), PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT));
    }

    private Notification ongoing() {
        Job j = jobs.isEmpty() ? new Job("PhoneDrop", "", true, null) : jobs.get(jobs.size() - 1);
        Intent stop = new Intent(this, TransferService.class).setAction(CANCEL);
        PendingIntent cancel = PendingIntent.getService(this, 1, stop, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        return builder(this, "transfers", "Running transfers", 2) // 2 = quiet
                .setSmallIcon(j.sending ? android.R.drawable.stat_sys_upload : android.R.drawable.stat_sys_download)
                .setContentTitle(j.title).setContentText(j.text)
                .setProgress(1000, Math.max(0, j.permille), j.permille < 0)
                .setOngoing(true).setOnlyAlertOnce(true)
                .addAction(new Notification.Action.Builder(null, "Cancel", cancel).build())
                .build();
    }

    private void show() {
        shownAt = System.currentTimeMillis();
        manager(this).notify(ONGOING, ongoing());
    }

    private void finish() {
        stopForeground(true);
        stopSelf();
    }

    @Override
    public int onStartCommand(Intent in, int flags, int id) {
        live = this;
        try {
            // Android requires this right after the start, even if the transfer is already over.
            if (Build.VERSION.SDK_INT >= 29) startForeground(ONGOING, ongoing(), 1); // 1 = data sync
            else startForeground(ONGOING, ongoing());
            shownAt = System.currentTimeMillis();
        } catch (RuntimeException e) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (in != null && CANCEL.equals(in.getAction())) {
            for (Job j : new ArrayList<Job>(jobs)) j.cancel.run();
        }
        if (jobs.isEmpty()) finish();
        return START_NOT_STICKY;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        try {
            cpu = ((PowerManager) getSystemService(POWER_SERVICE)).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "phonedrop:transfer");
            cpu.acquire(6 * 3600 * 1000L);
            wifi = ((WifiManager) getApplicationContext().getSystemService(WIFI_SERVICE))
                    .createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "phonedrop:transfer");
            wifi.acquire();
        } catch (RuntimeException ignored) { } // only makes it less sure while the screen is off
    }

    @Override
    public void onDestroy() {
        if (live == this) live = null;
        try { if (cpu != null && cpu.isHeld()) cpu.release(); } catch (RuntimeException ignored) { }
        try { if (wifi != null && wifi.isHeld()) wifi.release(); } catch (RuntimeException ignored) { }
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent i) { return null; }
}

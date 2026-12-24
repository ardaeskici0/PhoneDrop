package com.phonedrop.app;

import android.app.Activity;
import android.app.Dialog;
import android.content.Context;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.widget.Button;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;

/**
 * The app's look, shared with the PC window: black line work, soft lavender accents,
 * Montserrat, fully rounded buttons. Screens are built in code, so this is the style sheet.
 */
public class Ui {
    public static final int INK = 0xFF000000;
    public static final int MUTED = 0xFF6E6E76;
    public static final int ACCENT = 0xFFC4A1F5;   // buttons, highlights
    public static final int ACCENT_DEEP = 0xFF9D6BEA;
    public static final int PALE = 0xFFF1E8FD;     // illustration backgrounds, cards
    public static final int HAIR = 0xFFE4E2EA;
    public static final int BG = 0xFFFFFFFF;
    public static final int RED = 0xFFD92D3A;

    private static Typeface medium, semi, extra;

    private static void loadFonts(Context c) {
        if (medium != null) return;
        try {
            medium = Typeface.createFromAsset(c.getAssets(), "fonts/Montserrat-Medium.ttf");
            semi = Typeface.createFromAsset(c.getAssets(), "fonts/Montserrat-SemiBold.ttf");
            extra = Typeface.createFromAsset(c.getAssets(), "fonts/Montserrat-ExtraBold.ttf");
        } catch (Exception e) {
            medium = Typeface.DEFAULT;
            semi = Typeface.DEFAULT_BOLD;
            extra = Typeface.DEFAULT_BOLD;
        }
    }

    public static Typeface medium(Context c) { loadFonts(c); return medium; }
    public static Typeface semi(Context c) { loadFonts(c); return semi; }
    public static Typeface extra(Context c) { loadFonts(c); return extra; }

    public static int dp(Context c, float v) {
        return Math.round(v * c.getResources().getDisplayMetrics().density);
    }

    /** White status and navigation bars with dark icons, like the page underneath. */
    public static void lightBars(Activity a) {
        Window w = a.getWindow();
        w.setStatusBarColor(Color.WHITE);
        int flags = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR;
        if (Build.VERSION.SDK_INT >= 26) {
            w.setNavigationBarColor(Color.WHITE);
            flags |= 0x00000010; // SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
        }
        w.getDecorView().setSystemUiVisibility(flags);
    }

    public static TextView text(Context c, String s, float sp, int color, boolean bold) {
        TextView t = new TextView(c);
        t.setText(s);
        t.setTextSize(sp);
        t.setTextColor(color);
        t.setTypeface(bold ? extra(c) : medium(c));
        t.setLineSpacing(0, bold ? 1.08f : 1.25f);
        if (bold) t.setLetterSpacing(-0.015f);
        return t;
    }

    public static GradientDrawable shape(int fill, float radiusDp, Context c, int strokeColor, float strokeDp) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(fill);
        g.setCornerRadius(dp(c, radiusDp));
        if (strokeDp > 0) g.setStroke(dp(c, strokeDp), strokeColor);
        return g;
    }

    /** Pill button: lavender with black text, or white with a black outline. */
    public static Button button(Context c, String s, boolean primary) {
        Button b = new Button(c);
        b.setText(s);
        b.setAllCaps(false);
        b.setTextSize(15);
        b.setTypeface(extra(c));
        b.setStateListAnimator(null);
        b.setTextColor(INK);
        b.setBackground(primary ? shape(ACCENT, 999, c, 0, 0) : shape(Color.WHITE, 999, c, INK, 1.5f));
        b.setPadding(dp(c, 22), dp(c, 14), dp(c, 22), dp(c, 14));
        b.setGravity(Gravity.CENTER);
        b.setMinHeight(dp(c, 52));
        return b;
    }

    /** A found PC: pale lavender card with the name in bold and the address below. */
    public static Button pcRow(Context c, String name, String addr) {
        Button b = new Button(c);
        b.setAllCaps(false);
        b.setStateListAnimator(null);
        b.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        android.text.SpannableStringBuilder sb = new android.text.SpannableStringBuilder();
        sb.append(name);
        sb.setSpan(new android.text.style.RelativeSizeSpan(1.12f), 0, name.length(), 0);
        sb.setSpan(new android.text.style.ForegroundColorSpan(INK), 0, name.length(), 0);
        int start = sb.length();
        sb.append("\n").append(addr);
        sb.setSpan(new android.text.style.ForegroundColorSpan(MUTED), start, sb.length(), 0);
        sb.setSpan(new android.text.style.RelativeSizeSpan(0.86f), start, sb.length(), 0);
        b.setText(sb);
        b.setTextSize(15);
        b.setTypeface(extra(c));
        b.setLineSpacing(0, 1.2f);
        b.setBackground(shape(PALE, 20, c, 0, 0));
        b.setPadding(dp(c, 18), dp(c, 14), dp(c, 18), dp(c, 14));
        return b;
    }

    public static ImageView art(Context c, int drawable, int maxHeightDp) {
        ImageView iv = new ImageView(c);
        iv.setImageResource(drawable);
        iv.setAdjustViewBounds(true);
        iv.setMaxHeight(dp(c, maxHeightDp));
        iv.setScaleType(ImageView.ScaleType.FIT_CENTER);
        return iv;
    }

    public static EditText field(Context c, String hint) {
        EditText et = new EditText(c);
        et.setHint(hint);
        et.setTypeface(medium(c));
        et.setTextSize(16);
        et.setTextColor(INK);
        et.setHintTextColor(MUTED);
        et.setSingleLine(true);
        et.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        et.setBackground(shape(Color.WHITE, 12, c, INK, 1.5f));
        et.setPadding(dp(c, 14), dp(c, 12), dp(c, 14), dp(c, 12));
        return et;
    }

    public static LinearLayout.LayoutParams lp(Context c, int topDp) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        p.topMargin = dp(c, topDp);
        return p;
    }

    public static ProgressBar progress(Context c) {
        ProgressBar bar = new ProgressBar(c, null, android.R.attr.progressBarStyleHorizontal);
        bar.setMax(1000);
        bar.setProgressTintList(android.content.res.ColorStateList.valueOf(ACCENT_DEEP));
        bar.setIndeterminateTintList(android.content.res.ColorStateList.valueOf(ACCENT_DEEP));
        bar.setProgressBackgroundTintList(android.content.res.ColorStateList.valueOf(PALE));
        return bar;
    }

    /**
     * A rounded white sheet used for every dialog, so they match the rest of the app.
     * Optional pieces: art, title, big code, body, progress bar, up to two buttons.
     */
    public static class Sheet {
        public final Dialog dialog;
        public final LinearLayout col;
        public final TextView title, code, body;
        public final ProgressBar bar;
        private final LinearLayout buttons;
        private final Context c;

        public Sheet(Activity a) {
            c = a;
            dialog = new Dialog(a);
            dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
            col = new LinearLayout(a);
            col.setOrientation(LinearLayout.VERTICAL);
            int p = dp(a, 24);
            col.setPadding(p, p, p, dp(a, 20));
            col.setBackground(shape(Color.WHITE, 28, a, 0, 0));
            title = text(a, "", 22, INK, true);
            code = text(a, "", 38, INK, true);
            code.setLetterSpacing(0.08f);
            code.setGravity(Gravity.CENTER);
            code.setBackground(shape(PALE, 18, a, 0, 0));
            code.setPadding(0, dp(a, 14), 0, dp(a, 14));
            body = text(a, "", 15, MUTED, false);
            bar = Ui.progress(a);
            buttons = new LinearLayout(a);
            buttons.setOrientation(LinearLayout.HORIZONTAL);
            col.addView(title);
            col.addView(code, lp(a, 16));
            col.addView(body, lp(a, 12));
            col.addView(bar, lp(a, 16));
            col.addView(buttons, lp(a, 20));
            code.setVisibility(View.GONE);
            bar.setVisibility(View.GONE);
            dialog.setContentView(col);
            Window w = dialog.getWindow();
            if (w != null) {
                w.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));
                w.setLayout(Math.min(a.getResources().getDisplayMetrics().widthPixels - dp(a, 32), dp(a, 420)),
                        ViewGroup.LayoutParams.WRAP_CONTENT);
            }
        }

        public Sheet art(int drawable) {
            ImageView iv = Ui.art(c, drawable, 130);
            col.addView(iv, 0, lp(c, 0));
            ((LinearLayout.LayoutParams) title.getLayoutParams()).topMargin = dp(c, 16);
            return this;
        }

        public Sheet title(String s) { title.setText(s); return this; }
        public Sheet body(String s) { body.setText(s); return this; }
        public Sheet code(String s) { code.setText(s); code.setVisibility(s == null ? View.GONE : View.VISIBLE); return this; }
        public Sheet progress(int perMille) {
            bar.setVisibility(View.VISIBLE);
            bar.setIndeterminate(perMille < 0);
            if (perMille >= 0) bar.setProgress(perMille);
            return this;
        }

        public Sheet button(String label, boolean primary, final Runnable onClick) {
            Button b = Ui.button(c, label, primary);
            b.setOnClickListener(new View.OnClickListener() {
                public void onClick(View v) {
                    dialog.dismiss();
                    if (onClick != null) onClick.run();
                }
            });
            LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
            if (buttons.getChildCount() > 0) p.leftMargin = dp(c, 10);
            buttons.addView(b, p);
            return this;
        }

        public Sheet cancelable(boolean yes, final Runnable onCancel) {
            dialog.setCancelable(yes);
            dialog.setCanceledOnTouchOutside(false);
            if (onCancel != null) dialog.setOnCancelListener(new android.content.DialogInterface.OnCancelListener() {
                public void onCancel(android.content.DialogInterface d) { onCancel.run(); }
            });
            return this;
        }

        public Sheet show() {
            if (buttons.getChildCount() == 0) buttons.setVisibility(View.GONE);
            dialog.show();
            return this;
        }

        public void dismiss() { try { dialog.dismiss(); } catch (Exception ignored) { } }
    }
}

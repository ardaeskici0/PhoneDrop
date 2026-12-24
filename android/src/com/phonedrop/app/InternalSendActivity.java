package com.phonedrop.app;

/**
 * Same as ShareActivity, but only PhoneDrop itself can open it (android:exported="false"),
 * so files you just picked inside PhoneDrop are sent without a second question.
 */
public class InternalSendActivity extends ShareActivity {
    @Override
    protected boolean confirmFirst() { return false; }
}

package com.example.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;

class JProtectedReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        context.startActivity((Intent) intent.getParcelableExtra("next"));
    }
}

// Every use of the private final field is visible, and it holds only protected broadcasts.
public class JProtectedRegistrar {
    private final Context context;
    private final IntentFilter filter = new IntentFilter(Intent.ACTION_SCREEN_OFF);

    JProtectedRegistrar(Context context) {
        this.context = context;
        filter.addAction(Intent.ACTION_SCREEN_ON);
    }

    void register() {
        context.registerReceiver(new JProtectedReceiver(), filter);
    }
}

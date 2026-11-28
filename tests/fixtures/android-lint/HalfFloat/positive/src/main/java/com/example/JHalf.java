package com.example;

import android.util.Half;
import androidx.annotation.HalfFloat;

public class JHalf {
    @HalfFloat short field;

    @HalfFloat
    short make() { return Half.toHalf(1.5f); }

    short id(@HalfFloat short h) { return h; }
    int toI(@HalfFloat short h) { return h; }
    void take(@HalfFloat short h) {}

    void arithmetic(@HalfFloat short param, short plain) {
        int a = Half.toHalf(1.5f) + 1;
        int d = param + 1;
        int f = -param;
        String g = "x" + param;
        int i = make() * 2;
        int j = field + field;
        int k = Half.MAX_VALUE + 1;
        int m = Half.toHalf(1f) + plain;
        int n = Half.toHalf(1f) + param;
        int o = id(param) + 1;
        field = (short) (field + 1);
        param += 1;
    }

    void calls(@HalfFloat short param, short plain) {
        float b = Half.toFloat(Half.toHalf(1.5f));
        float q = Half.toFloat(param) + 1f;
        Half.toFloat(field);
        int g = toI(param);
        take(1);
        Object o = new Short(param);
        short[] arr = {param};
        int abs = Math.abs(param);
    }

    void resources() {
        take(R.string.app_name);
        take(R.dimen.d);
        Half.toFloat(R.color.c);
    }
}

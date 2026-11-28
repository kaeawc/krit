package com.example;

import android.util.Half;
import androidx.annotation.HalfFloat;

public class JNoWidening {
    @HalfFloat short field;

    short id(@HalfFloat short h) { return h; }
    void take(@HalfFloat short h) {}

    @HalfFloat
    short ret(@HalfFloat short p) {
        return p;
    }

    void uses(@HalfFloat short param, short plain, boolean flag) {
        short a = param;
        int b = param;
        short c;
        c = param;
        field = param;
        short e = flag ? param : plain;
        short f = id(param);
        take(field);
        take(Half.toHalf(1f));
        boolean k = Half.toHalf(1f) == plain;
        param++;
        int cast = (int) param;
        take((short) (plain + 1));
        take((short) 1);
        Half.toFloat((short) 0x3c00);
        Object r = Half.valueOf(param);
        boolean l = param == plain;
        take(flag ? param : plain);
    }
}

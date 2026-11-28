package com.example;

import androidx.window.embedding.DividerAttributes;

public class JBuilders {
    void build() {
        new DividerAttributes.FixedDividerAttributes.Builder().setWidthDp(1).build();
    }
}

package com.example;

import androidx.annotation.RequiresFeature;

public class JCamera {
    @RequiresFeature(name = "torch", enforcement = "com.example.JCamera#hasTorch")
    void torch() {}

    static boolean hasTorch(String name) { return true; }

    void use(Camera camera) {
        torch();
        if (hasTorch("torch")) {
            torch();
        }
        // Declared in another file.
        new Camera().open();
    }
}

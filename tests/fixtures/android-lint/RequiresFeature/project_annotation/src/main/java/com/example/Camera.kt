package com.example

import androidx.annotation.RequiresFeature

object Features {
    fun has(name: String): Boolean = true
}

class Camera {
    @RequiresFeature(name = "camera", enforcement = "com.example.Features#has")
    fun open() {}

    fun reopen() {
        open()
    }
}

fun use(camera: Camera) {
    camera.open()
    Camera().open()
    if (Features.has("camera")) {
        camera.open()
    }
    if (Features.has("flash")) {
        camera.open()
    }
}

package com.example.lifecycle

// The base class the example.RequiredOverride rule checks against
// (its default `baseClass` option), and an intermediate class, so a
// screen in another file extends the base only transitively.
abstract class BaseScreen {
    open fun onDestroy() {}
}

abstract class TrackedScreen : BaseScreen()

package com.example.positive

import com.example.lifecycle.TrackedScreen

// Extends BaseScreen through TrackedScreen and does not override
// onDestroy: example.RequiredOverride flags line 7.
class LeakyScreen : TrackedScreen()

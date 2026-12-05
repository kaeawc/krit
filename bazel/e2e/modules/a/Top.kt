package modules.a

import modules.b.bridge
import modules.c.implApi

fun top(x: Int): Int = bridge(x) + siblingOnly(x) + implApi(x)

package e2e.reach.use

import e2e.reach.api.Beacon

fun Beacon.check() = crossPing()

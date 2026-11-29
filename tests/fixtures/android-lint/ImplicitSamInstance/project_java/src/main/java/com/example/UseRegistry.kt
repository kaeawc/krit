package com.example

class UseRegistry(private val registry: Registry) {
    fun tick() {}

    fun use() {
        val l = { tick() }
        registry.addListener(l)
        registry.removeListener(l)
        registry.isCurrent(l)
        registry.run(l)
        registry.removeListener(::tick)
        registry.removeListener { tick() }
        registry.removeCallback(Runnable { tick() })
    }
}

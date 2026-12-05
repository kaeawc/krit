package modules

import modules.a.extraOnly

// Listed only in the report's srcs, so no target compiles it: it belongs to
// no module, and ModuleDeadCode reports nothing here. Its call to extraOnly
// still counts as a use.
fun extraUnused(x: Int): Int = extraOnly(x) + 2

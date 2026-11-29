### Fixed
- `UnsafeIntentLaunch`, `UnspecifiedRegisterReceiverFlag` and `BroadcastReceiverExportedFlagMissing` scale linearly
  with the number of `registerReceiver` calls in a file or function: 2,000 registrations in one function now take
  about 1.2 s instead of 8 s. The filter walks index each function once, and `perfguard scale` gains a case that
  catches a regression (#1835).
- A filter held in a private `val` (Kotlin) or `private final` field (Java) gets its actions from every use in its
  class, as Lint reads it: `UnsafeIntentLaunch` stays silent when they are all protected broadcasts, and
  `UnspecifiedRegisterReceiverFlag` reports a custom action another member adds, or "an IntentFilter that cannot be
  inspected by lint" when the filter is handed to another function. A `this.filter` argument is read as the member,
  and a Java local declared in an earlier `switch` case group is in scope in the later ones (#1835).

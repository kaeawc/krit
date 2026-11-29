### Fixed
- A daemon-delegated `--no-cache` scan is a cold baseline. The daemon reused the type facts, resolver and code index
  that earlier requests had built in memory, possibly from a stale tree; it now builds them afresh for that request,
  and a daemon too old to confirm this gets no delegation, so `--no-daemon` is no longer needed for a cold
  baseline (#1947).

### Fixed
- The daemon probe waits up to 2s for a socket that exists to accept, instead of 200ms, so a live daemon under load is no longer treated as absent and bypassed. A missing socket file or a socket with no listener still returns at once. With `--verbose`, a probe timeout prints one line naming the socket and the timeout before the scan falls back to in-process (#2282).

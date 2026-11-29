### Fixed
- A daemon started with `--repo` naming a symlink to the checkout analyzes the tree. Source collection and the
  daemon's file watcher never descended into a scan root that is itself a symlink, so every scan reported 0 files and
  no edit was seen; a cold run through the same link found them. Symlinked directories below the root are still not
  followed (#1939).

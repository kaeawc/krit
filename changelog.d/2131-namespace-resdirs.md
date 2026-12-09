### Added
- The Gradle model lists each Android component's `namespace` and `resDirs` from AGP's Variant API (#2131). krit's
  R classes for an unbuilt checkout use them: a module whose namespace a convention plugin sets gets its R class,
  and a variant reads only its own source sets' res directories, never another flavor's.

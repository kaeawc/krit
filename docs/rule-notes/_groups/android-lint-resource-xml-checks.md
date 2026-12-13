---
title: "Android Lint Resource XML Checks"
section: "Android Lint ports"
rules:
  - StringEscaping
  - InvalidNavigation
  - ValidRestrictions
  - ValidActionsXml
  - RelativeClassResolution
---

Ports of Android Lint 32.4.1 resource checks, with recorded Lint output under `tests/fixtures/android-lint/<RuleID>/`.
Cases whose resources AGP cannot compile carry `lint-standalone.txt` and are recorded with Lint's own CLI.

- `StringEscaping` (error) runs aapt's escape scanner over the first text or CDATA node of every `<string>`, and of
  every item of a `<string-array>` or `<plurals>`, in all values folders: an apostrophe outside double quotes and not
  preceded by `\`, or a non-hex character in a `\u` escape. Entities are decoded first, so `&apos;` counts.
- `InvalidNavigation` (warning) reports a `<navigation>` with children but no `app:startDestination`, one whose value
  is not an `@id/` reference, and one whose start destination is neither a child's `android:id` nor the root id of
  an `<include>`d graph. An include of a graph that is not in the scan's resources ends the check, as in Lint.
- `ValidRestrictions` (fatal) validates `res/xml*/` files rooted at `<restrictions>`: required `key`, `title` and
  `restrictionType`, unique literal keys, `entries`/`entryValues` for choice and multi-select, a `defaultValue` for
  hidden, an `Integer.decode`-able integer default, nesting only under `bundle` and `bundle_array`, and Lint's size
  limits.
- `ValidActionsXml` (fatal, opt-in as in Lint) validates `res/xml*/` App Actions descriptors rooted at `<actions>`
  (and reports a root `<action>`): each element under its required parent (`<action>` in `<actions>`, `<parameter>`,
  `<fulfillment>` and `<action-display>` in `<action>`, `<parameter-mapping>` in `<fulfillment>`,
  `<entity-set-reference>` in `<parameter>`), no nesting, required `intentName`, `name`, `urlTemplate`, `urlFilter`,
  `intentParameter` and `urlParameter` (the last three literal, not references), unique parameter names and intent
  parameters, a `<parameter-mapping>` for every RFC 6570 variable of the URL template and none for a variable it
  lacks, a `<fulfillment>` or an `<entity-set-reference>` per action, at least one template without a required
  mapping, and BCP-47 `supportedLocales`. A descriptor without those problems in an app module whose manifest
  `<application>` has children but no `<meta-data android:name="com.google.android.actions">` naming it is reported
  as unregistered; krit reads the module's own manifests, not the merged one.
- `RelativeClassResolution` (fatal; warning when the applicationId equals the namespace) reports
  `layout_behavior` or `layoutManager` values starting with `.` in layouts. The namespace and applicationId are read
  from literal assignments in the module's build script (or the manifest package); without a namespace the check is
  skipped.

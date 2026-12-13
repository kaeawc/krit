### Added
- `ValidActionsXml` (opt-in, fatal) ports Android Lint's `ActionsXmlDetector`: it validates App Actions descriptors
  in `res/xml` (element parents, nesting, required and literal attributes, duplicate parameters, URL template
  variables and their `<parameter-mapping>`s, fulfillments, BCP-47 `supportedLocales`) and reports a valid descriptor
  that an app module's manifest does not register under `com.google.android.actions` (#1124).

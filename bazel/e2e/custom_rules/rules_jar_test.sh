#!/usr/bin/env bash
# krit_rules_library's jar has the manifest attributes and the services file.
set -euo pipefail
jar="$1"
manifest=$(unzip -p "$jar" META-INF/MANIFEST.MF | tr -d '\r')
for want in "Krit-SDK-Version: 0.5.0" "Krit-Vendor-Id: e2e" "Krit-Default-Severity: error"; do
  grep -qxF -- "$want" <<<"$manifest" || { echo "manifest lacks '$want':"; echo "$manifest"; exit 1; } >&2
done
services=$(unzip -p "$jar" META-INF/services/dev.jasonpearson.krit.api.KritRule | tr -d '\r')
want=$'e2e.rules.NoFixmeRule\ne2e.rules.UnusedMarkerRule\ne2e.rules.PingTypeRule\ne2e.rules.CrossPingTypeRule'
[ "$services" = "$want" ] || { echo "unexpected services file:"; echo "$services"; exit 1; } >&2
# Capture the listing first: with pipefail, grep -q exiting early would fail unzip with SIGPIPE.
listing=$(unzip -l "$jar")
grep -qF 'e2e/rules/NoFixmeRule.class' <<<"$listing" || { echo "jar lacks the compiled rules:"; echo "$listing"; exit 1; } >&2

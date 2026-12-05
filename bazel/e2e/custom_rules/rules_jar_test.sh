#!/usr/bin/env bash
# krit_rules_library's jar has the manifest attributes and the services file.
set -euo pipefail
jar="$1"
manifest=$(unzip -p "$jar" META-INF/MANIFEST.MF | tr -d '\r')
for want in "Krit-SDK-Version: 0.5.0" "Krit-Vendor-Id: e2e" "Krit-Default-Severity: error"; do
  grep -qxF -- "$want" <<<"$manifest" || { echo "manifest lacks '$want':"; echo "$manifest"; exit 1; } >&2
done
services=$(unzip -p "$jar" META-INF/services/dev.jasonpearson.krit.api.KritRule | tr -d '\r')
want=$'e2e.rules.NoFixmeRule\ne2e.rules.UnusedMarkerRule'
[ "$services" = "$want" ] || { echo "unexpected services file:"; echo "$services"; exit 1; } >&2
unzip -l "$jar" | grep -q 'e2e/rules/NoFixmeRule.class' || { echo "jar lacks the compiled rules" >&2; exit 1; }

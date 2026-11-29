#!/usr/bin/env bash
# Prints this machine's CPU model, for perf reports that compare runs across
# runners with the same CPU count but different hardware (#1980).
set -uo pipefail
model=""
case "$(uname -s)" in
	Darwin) model=$(sysctl -n machdep.cpu.brand_string 2>/dev/null) ;;
	*)
		model=$(lscpu 2>/dev/null | sed -n 's/^Model name:[[:space:]]*//p' | head -n 1)
		[ -n "$model" ] || model=$(sed -n 's/^model name[[:space:]]*:[[:space:]]*//p' /proc/cpuinfo 2>/dev/null | head -n 1)
		;;
esac
printf '%s\n' "${model:-unknown CPU model}"

### Changed
- The scan verb's remaining feature flags live in their own flag groups: experiments (`experimentFlags`), rule
  sampling and audit (`auditFlags`), `--diff`/`--delta` (`changeScopeFlags`), config sources (`configFlags`),
  `--min-sdk`/`--target-sdk` (`sdkFlags`), `--list-rules` (`listRulesFlags`) and daemon delegation
  (`delegationFlags`). Flag names, defaults and usage text are unchanged (#2198).

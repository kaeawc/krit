# Krit - IntelliJ IDEA Setup

## Prerequisites

- `krit-lsp` binary on your `$PATH` (build with `go build -o krit-lsp ./cmd/krit-lsp/`)
- IntelliJ IDEA 2024.2+ (built-in LSP support) **or** the [LSP4IJ](https://plugins.jetbrains.com/plugin/23257-lsp4ij) plugin for older versions and Android Studio

## Using IntelliJ 2024.2+ Built-in LSP

1. Open **Settings > Languages & Frameworks > Language Servers**
2. Click **+** to add a new server
3. Set the name to `krit`
4. Set the command to `krit-lsp`
5. Under **File Patterns**, add `*.kt` and `*.kts`
6. Click **Apply**

## Using LSP4IJ Plugin

1. Install [LSP4IJ](https://plugins.jetbrains.com/plugin/23257-lsp4ij) from the JetBrains Marketplace
2. Open **Settings > Languages & Frameworks > Language Server Protocol > Server Definitions**
3. Add a new **Executable** server definition:
   - **Name**: `krit`
   - **Command**: `krit-lsp`
   - **Language mappings**: `kotlin`

Android Studio has no built-in LSP client, so use LSP4IJ there, with the same server definition.

## Settings Snippet

If your editor tooling accepts JSON-based LSP configuration:

```json
{
  "lsp": {
    "krit": {
      "command": ["krit-lsp"],
      "languages": ["kotlin"],
      "initializationOptions": {
        "configPath": "",
        "fir": "auto",
        "firLatencyBudgetSeconds": 60
      }
    }
  }
}
```

Leave `configPath` empty to auto-detect `krit.yml` / `.krit.yml` from the project root.

## FIR Diagnostics

`krit-lsp` reports the findings `krit --fir` reports for a file once the project has an exported build model and
`krit-fir.jar` is available (`KRIT_FIR_JAR`, `~/.krit/jars`, or next to the binary). It checks a file when it is
opened and each time it is saved; while you type, the editor shows the faster source-only findings.

1. Export the model from the project root and re-run it after changing build files or dependencies:
   - Gradle: `./gradlew kritExportModel` writes `.krit/gradle-model/`
     (see [Gradle model](../../docs/configuration.md#gradle-model)).
   - Bazel: `bazel run @krit//:export_model -- //...` writes `.krit/bazel-model/`
     (see [Exporting a model](../../docs/integrations.md#exporting-a-model-for-krit-the-lsp-and-mcp)).
2. Install Java 21 or newer and set `JAVA_HOME` for the IDE, so `krit-lsp` can start krit-fir.
3. Leave `fir` at `auto`, or set it to `on` or `off`. `firLatencyBudgetSeconds` bounds one check; past it the
   source-only findings stay.

In a Bazel workspace (`MODULE.bazel`, `WORKSPACE` or `WORKSPACE.bazel` at the root), the IDE shows one warning
when `.krit/bazel-model/` is missing, cannot be read, or lists classpath jars that are gone (after `bazel clean` or a
BUILD change). It names `bazel run @krit//:export_model -- //...`; `krit-lsp` never runs Bazel itself. A change to a
`BUILD`, `BUILD.bazel`, `MODULE.bazel` or `.bazelrc` file, or to the model directory, re-reads the model and re-runs
the check, and a warning appears again only when the problem changes.

If FIR cannot compile a file, the IDE shows one message per session naming the main cause, such as an unresolved
reference from a library missing from the model.

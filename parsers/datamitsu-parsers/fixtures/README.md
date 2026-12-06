# Recorded tool output

Every parser the reference configuration wires has two recordings here, taken
from the real tool rather than written by hand:

- `clean.*` — a run over input the tool accepts: exit 0 and no finding. The
  parser must return no diagnostic.
- `findings.*` — a run over input with findings. `src/tools/fixtures.rs` asserts
  the parser's diagnostics field by field.

Each recording is three files: `.stdout` and `.stderr` hold the tool's streams
byte for byte, `.exit` its exit code. Absolute paths the tools printed are
rewritten to `/work/<tool>` and `/home/user`; nothing else is edited.

A parser that answers every output with nothing passes a clean-output test and
fails its findings test. A tool release that changes the output format is caught
when its recording is taken again, which is why a tool bump in a configuration
re-records the tool's pair here and runs `cargo test`.

These are test data. They are not compiled into the module: its bytes do not
change when a recording does.

## Tools and arguments

Recorded with the versions the reference configuration pinned at the time, with
the arguments it passes (minus cache paths, and `--no-config` for golangci-lint
so a repository config cannot enable other linters):

| Parser          | Tool and version                      | Arguments                                                                                                                  |
| --------------- | ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `actionlint`    | actionlint v1.7.12                    | `-no-color -format '{{json .}}' <workflow>`                                                                                |
| `checkmake`     | checkmake v0.3.2                      | `--format={{.LineNumber}}:{{.Rule}}:{{.Violation}}\n <makefile>`                                                           |
| `cspell`        | cspell 10.0.1                         | `lint -c cspell.json --quiet --no-must-find-files --unique <file>`                                                         |
| `dclint`        | dclint 3.1.0                          | `--formatter json <compose file>`                                                                                          |
| `dotenv_linter` | dotenv-linter v4.0.0                  | `check <file>`                                                                                                             |
| `eslint`        | eslint 10.9.0                         | `--quiet --format=json -c eslint.config.mjs <file>`                                                                        |
| `golangci_lint` | golangci-lint v2.13.1                 | `run --no-config --allow-parallel-runners --output.json.path=stdout`                                                       |
| `hadolint`      | hadolint v2.15.1                      | `-c hadolint.yaml --format=json <dockerfile>`                                                                              |
| `harper_cli`    | harper-cli v2.8.0                     | `lint --dialect us --format compact <file>`                                                                                |
| `ktfmt`         | ktfmt 0.62                            | `--dry-run --set-exit-if-changed <files>` (syntax fixture contains emoji before the error)                                 |
| `ktlint`        | ktlint 1.8.0                          | `--reporter=json --log-level=none <files>` (function naming enabled in `.editorconfig`)                                    |
| `swiftlint`     | SwiftLint 0.65.1 (Linux amd64 static) | `lint --reporter json --quiet --only-rule force_cast --only-rule trailing_whitespace --only-rule trailing_newline <files>` |
| `ty`            | ty 0.0.82                             | `check --output-format concise <file>`                                                                                     |
| `sqruff`        | sqruff 0.40.0                         | `lint --config .sqruff --format json --parsing-errors <file>`                                                              |
| `vacuum`        | vacuum 0.30.6                         | `lint --github-annotations --no-banner --no-style --no-update-check --fail-severity warn <file>`                           |
| `protolint`     | protolint v0.57.0                     | `lint --reporter json <file>`                                                                                              |
| `tsc`           | TypeScript 7.0.2                      | `--noEmit` in a directory with a strict `tsconfig.json`                                                                    |
| `vale`          | vale v3.18.0                          | `--config .vale.ini --output JSON <file>` (`BasedOnStyles = Vale`)                                                         |
| `yamllint`      | yamllint 1.38.0                       | `-c .yamllint.yaml --strict -f parsable <file>` (`extends: default`)                                                       |

To record a pair again, run the tool through the configuration's own app
(`datamitsu exec <app> -- <arguments>`) over a clean input and over one with a
few findings, write stdout, stderr and the exit code into the three files, and
update the expected diagnostics in `src/tools/fixtures.rs`. A findings recording
that parses to nothing fails the test, whatever the expectations say.

## Formats

Real tools printing a standard format on request, under the format's key, named
`<tool>-clean` and `<tool>-findings`. `src/format/fixtures.rs` requires each to be
recognized by its format parser and, unless it printed nothing, by the sniffer,
which must pick that format and read the same findings; the findings recordings
are asserted field by field. Paths the tools printed are rewritten to `/work`.

| Format               | Tool and version                         | Arguments                                                                     |
| -------------------- | ---------------------------------------- | ----------------------------------------------------------------------------- |
| `azure-logissue`     | ruff 0.16.8                              | `check --no-cache --isolated --output-format azure <file>`                    |
| `checkstyle-xml`     | hadolint 2.14.0                          | `-f checkstyle <dockerfile>`                                                  |
| `checkstyle-xml`     | ShellCheck 0.11.0                        | `-f checkstyle <script>`                                                      |
| `checkstyle-xml`     | oxlint 1.79.0                            | `--format checkstyle <file>`                                                  |
| `checkstyle-xml`     | TFLint 0.64.0 (ruleset.terraform 0.15.0) | `-f checkstyle` in the module's directory                                     |
| `codeclimate`        | ruff 0.16.8                              | `check --no-cache --isolated --output-format gitlab <file>`                   |
| `gcc`                | ShellCheck 0.11.0                        | `-f gcc <script>`                                                             |
| `gcc`                | typos 1.49.0                             | `--format brief <file>`                                                       |
| `github-annotations` | ruff 0.16.8                              | `check --no-cache --isolated --output-format github <file>`                   |
| `junit-xml`          | golangci-lint v2.13.1                    | `run --no-config --enable-only errcheck --output.junit-xml.path=stdout ./...` |
| `junit-xml`          | ruff 0.16.8                              | `check --no-cache --isolated --output-format junit <file>`                    |
| `sarif`              | ruff 0.16.8                              | `check --no-cache --isolated --output-format sarif <file>`                    |

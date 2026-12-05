# Parser rules

## Output Parsers

- A parser in `parsers/datamitsu-parsers` never invents a level: it sets
  `severity` only from a token the tool printed, read with `severity::of` from
  its descriptor's `severities` — not for every finding, not for stderr text or
  output that would not decode. A finding without a token stays `None`; the core
  resolves it from the exit code. `source` is the tool's name, `code` the rule and
  nothing else, positions 1-based with an exclusive end column, and
  `column_unit` measured on the real tool or the parser listed in
  `UNKNOWN_COLUMN_UNITS`. `src/contract.rs` checks every parser against its
  `SAMPLES` and recorded fixtures, and requires its `POSITIONS` row.
- Every output of `fix`/`lint`/`check` is parsed (`parseFileDiagnostics`,
  `extract`): the declared parser, then — when there is none, or it failed, did
  not recognize the output, or gave an empty ABI 1 answer under a non-zero exit
  — the embedded fallback's sniffer, never a declared module's `fallback` key.
  What read the findings is `ProcessResult.Provenance` (`parser`, `format`,
  `fallback:<format>`) and `ParserModule` (whose contract the `failOn` gate
  asks). A stdout-mode formatter's stdout reaches no parser; a line format the
  fallback recognized keeps only lines naming a file on disk. The runner always
  wires a parser, since the fallback needs no configuration; the language server
  wires the fallback alone (`internal/lsp/parser.go`), because the passes it
  records go into the cache the CLI reuses and may only be ones the CLI would
  record.
- The core reads parse answers of ABI 1 (an array) and 2 (an object) and
  descriptor schemas 1–3, a newer schema as the newest known, unknown fields
  ignored (`parsermanager.DecodeResponse`, `normalizeSchema`); the released
  module in `testdata/released`, `echo.wasm` and a hand-assembled later-release
  module (`compat_test.go`) hold it to that. An ABI 1 module stays supported
  while the latest wrapper release pins one and two minor releases after; an
  outdated one is named by `config show`, `devtools parsers list` and `-v`,
  never by a plain run.
- A change under `parsers/` rebuilds `internal/parsermanager/testdata/echo.wasm`
  and regenerates `website/docs/reference/parser-catalog.md` in the same change,
  both through `task build:parsers:fixture`
  (`internal/parsermanager/testdata/README.md`); the released module in
  `testdata/released` is never rebuilt.
- The Rust release is `parsers/rust-toolchain.toml`: CI and the release install
  it with `rustup toolchain install` and run cargo in `parsers/`, where rustup
  finds the file. `parsers/embedded.lock` and the digest in
  `parsers/embedded.Dockerfile` name the same release; a Rust upgrade changes
  the three together, with the embedded module.
- `internal/parsermanager/embedded/fallback.wasm` is the format-only build of the
  crate (`--no-default-features --features format`) the core serves under the
  reserved module name `embedded` and runs as its fallback. It is part of the
  binary, not a distribution channel: never read a configuration's module from it
  or pin it anywhere. It is committed only with its CI byte gate: change it only
  through `task build:parsers:embedded` (a digest-pinned container) or the gate's
  `embedded-fallback-wasm` artifact, together with `fallback.wasm.sources`
  (`go run ./internal/parsermanager/embedded/cmd/sourcehash`), at most once per
  stack. A file the format build compiles is listed in
  `parsers/datamitsu-parsers/embedded-sources.txt`; the tool parsers are not in
  it, so editing one needs no rebuild. The crate keeps `tinyjson` as its only
  dependency — the XML formats are read by a hand-written tokenizer — and gets no
  build script.

## Kotlin parser recordings

ktfmt dry-run writes changed Kotlin paths to stdout without a message, rule, level or position;
its parser keeps the path as the message and leaves those missing fields unset. Syntax errors
carry an `error` token and 1-based UTF-16 columns. ktlint's JSON reporter uses the `errors` key
as its level token and also counts columns in UTF-16. Both recordings use synthetic inputs
with an emoji before the diagnostic to distinguish code units from bytes and code points.

## Python, SQL and OpenAPI parser recordings

ty's concise reporter carries rule names and 1-based Unicode scalar columns.
sqruff's JSON reporter maps filenames to findings and emits parsing errors only
with --parsing-errors; its printed Warning level stays a warning even when the
process fails. JSON ranges with identical start/end points do not supply a span.
An unchanged sqruff fix prints "N files processed, nothing to fix." even with
--format json; recognize that precise success summary so its fix verdict is cached.
vacuum's annotation reporter carries the actual document filename and the rule in
title; retain those fields instead of using the filename-free legacy JSON report.
Emoji probes establish Unicode scalar columns for all three pinned reporters.
The tooling_strategy_test.go test loads their real recordings through the public
WASM fixture. Parser changes still require build:parsers:fixture and a future
published artifact before a consuming config can update its release pin.

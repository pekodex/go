<!-- pekodex:header:start -->
<div align="center">
  <img src="assets/logo.png" alt="Pekodex Go" width="140" />

  <h1>Pekodex Go</h1>

  <p><strong>Official Go runtime, single-binary CLI, and MCP server for the Pekodex v1 declarative manga scraping engine.</strong></p>

  <p>
    <a href="https://pkg.go.dev/github.com/pekodex/go"><img src="https://img.shields.io/badge/Go-Reference-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go Reference" /></a>
    <a href="https://github.com/pekodex/go/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/pekodex/go/ci.yml?branch=main&style=flat-square&label=CI" alt="CI" /></a>
    <a href="https://github.com/pekodex/spec"><img src="https://img.shields.io/badge/Pekodex-v1-2EA44F?style=flat-square" alt="Pekodex v1" /></a>
    <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue?style=flat-square" alt="MIT License" /></a>
  </p>

  <p>
    <a href="https://github.com/pekodex/spec">Spec</a> ·
    <a href="https://github.com/pekodex/sources">Sources</a> ·
    <a href="https://github.com/pekodex/go"><strong>Go</strong></a> ·
    <a href="https://github.com/pekodex/dart">Dart</a>
  </p>
</div>
<!-- pekodex:header:end -->

## Packages

- `github.com/pekodex/go` — Core declarative engine (`SourceManifest`, `Source`, recursive `extends` preset inheritance, JSONPath, HTML/CSS extraction via `goquery`, template expressions, transforms, per-host rate limiting, WAF detection, automatic chapter pagination, and static manifest validator).
- `github.com/pekodex/go/tools` — Site inspector (`InspectSite`), selector/JSONPath prober (`ProbeURL`), chained live verifier (`TestFileLive`), multisrc generator (`GenerateMultisrc`), and Markdown doc generator (`GenerateForFile`).
- `github.com/pekodex/go/mcp` — Stdio JSON-RPC 2.0 MCP server exposing `pekodex_inspect_site`, `pekodex_probe_url`, `pekodex_validate_manifest`, `pekodex_test_source_live`, `pekodex_list_presets`, and `pekodex_generate_source_doc`.
- `github.com/pekodex/go/cmd/pekodex` — Official CLI binary.

## Install CLI

```bash
go install github.com/pekodex/go/cmd/pekodex@latest
```

## CLI Usage

```bash
pekodex validate ../sources/sources
pekodex generate --health ../sources/data/sources-health.json --out ../sources/sources/generated
pekodex inspect https://example-scan.com
pekodex probe https://example-scan.com --expr "div.bsx a::attr(href)" --type html
pekodex test-live ../sources/sources/mangaball.json --lang pt-BR
pekodex doc ../sources/sources/mangaball.json --out docs/mangaball.md
pekodex mcp --sources-dir ../sources/sources
```

## Library Example

```go
manifest, err := pekodex.LoadFile("sources/mangaball.json", "sources")
if err != nil {
    log.Fatal(err)
}
src := pekodex.NewSource(manifest, nil, "pt-BR")
page, err := src.Popular(ctx, 1, "pt-BR")
```

## Testing & Conformance

```bash
go vet ./...
PEKODEX_SPEC_DIR=../spec go test -race -v ./...
```

<!-- pekodex:footer:start -->
## Ecosystem

| Repository | Description |
| --- | --- |
| [`pekodex/spec`](https://github.com/pekodex/spec) | Language-agnostic specification, JSON Schema & Golden Conformance Suite |
| [`pekodex/sources`](https://github.com/pekodex/sources) | Official catalog of declarative source manifests, presets & AI tooling |
| [`pekodex/go`](https://github.com/pekodex/go) | Official Go runtime, single-binary `pekodex` CLI & MCP server |
| [`pekodex/dart`](https://github.com/pekodex/dart) | Official pure-Dart runtime, `peko` CLI & MCP server for Flutter and Dart |

## License

MIT — see [`LICENSE`](./LICENSE).

<div align="center">
  <sub>Part of the <a href="https://github.com/pekodex"><strong>Pekodex</strong></a> ecosystem · Built for Kiwi Mangá</sub>
</div>
<!-- pekodex:footer:end -->

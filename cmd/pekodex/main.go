package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	pekodex "github.com/pekodex/go"
	"github.com/pekodex/go/mcp"
	"github.com/pekodex/go/tools"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]
	ctx := context.Background()

	var exitCode int
	switch cmd {
	case "validate":
		exitCode = runValidate(args)
	case "generate":
		exitCode = runGenerate(args)
	case "inspect":
		exitCode = runInspect(ctx, args)
	case "probe":
		exitCode = runProbe(ctx, args)
	case "test-live":
		exitCode = runTestLive(ctx, args)
	case "doc":
		exitCode = runDoc(ctx, args)
	case "mcp":
		exitCode = runMCP(ctx, args)
	case "-h", "--help", "help":
		printUsage()
		exitCode = 0
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		exitCode = 1
	}
	os.Exit(exitCode)
}

func printUsage() {
	fmt.Println(`Pekodex CLI (Go) — Declarative manga scraping engine toolkit

Usage:
  pekodex validate <file-or-dir> [--presets-dir <dir>] [--strict]
  pekodex generate [--health data/sources-health.json] [--out sources/generated] [--themes madara,mangathemesia] [--include-nsfw] [--include-protected]
  pekodex inspect <url>
  pekodex probe <url> --expr <selector|jsonpath> [--type html|json] [--method GET|POST] [--limit 5]
  pekodex test-live <manifest.json> [--presets-dir <dir>] [--lang <lang>] [--no-image-head] [--json]
  pekodex doc <manifest.json> [--presets-dir <dir>] [--out <file.md>] [--live] [--lang <lang>]
  pekodex mcp [--sources-dir sources]`)
}

func runValidate(args []string) int {
	fsFlags := flag.NewFlagSet("validate", flag.ContinueOnError)
	presetsDir := fsFlags.String("presets-dir", "", "Base directory for resolving extends presets")
	strict := fsFlags.Bool("strict", false, "Treat warnings as errors")

	target, rest := splitPositionalFirst(args)
	if err := fsFlags.Parse(rest); err != nil {
		return 1
	}
	if target == "" && fsFlags.NArg() > 0 {
		target = fsFlags.Arg(0)
	}
	if target == "" {
		target = "sources"
	}

	info, err := os.Stat(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}

	var files []string
	if info.IsDir() {
		_ = filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
				files = append(files, p)
			}
			return nil
		})
		sort.Strings(files)
	} else {
		files = []string{target}
	}

	if len(files) == 0 {
		fmt.Fprintf(os.Stderr, "No JSON manifests found in %s\n", target)
		return 1
	}

	passed, failed, warnings := 0, 0, 0
	for _, f := range files {
		res := pekodex.ValidateFile(f, *presetsDir)
		warnings += len(res.Warnings())
		if res.IsValid() && (!*strict || len(res.Warnings()) == 0) {
			passed++
		} else {
			failed++
			fmt.Printf("FAIL %s\n", f)
			for _, iss := range res.Issues {
				fmt.Printf("  %s\n", iss.String())
			}
		}
	}

	fmt.Printf("Validated %d manifest(s): %d passed, %d failed, %d warning(s).\n", len(files), passed, failed, warnings)
	if failed > 0 {
		return 1
	}
	return 0
}

func runGenerate(args []string) int {
	fsFlags := flag.NewFlagSet("generate", flag.ContinueOnError)
	healthPath := fsFlags.String("health", "data/sources-health.json", "Path to sources-health.json")
	outDir := fsFlags.String("out", "sources/generated", "Output directory for generated manifests")
	themesCSV := fsFlags.String("themes", "madara,mangathemesia", "Comma-separated theme names")
	includeNSFW := fsFlags.Bool("include-nsfw", false, "Include NSFW sources")
	includeProtected := fsFlags.Bool("include-protected", false, "Include WAF-protected sources")
	presetsRel := fsFlags.String("presets-rel", "../../presets", "Relative path from generated/<theme> to presets")

	if err := fsFlags.Parse(args); err != nil {
		return 1
	}

	themes := map[string]bool{}
	for _, t := range strings.Split(*themesCSV, ",") {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" {
			themes[t] = true
		}
	}

	report, err := tools.GenerateMultisrc(tools.MultisrcGenerateOptions{
		HealthFilePath:      *healthPath,
		OutputDir:           *outDir,
		Themes:              themes,
		IncludeNSFW:         *includeNSFW,
		IncludeProtected:    *includeProtected,
		PresetsRelativePath: *presetsRel,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	printJSON(report)
	return 0
}

func runInspect(ctx context.Context, args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: pekodex inspect <url>")
		return 1
	}
	report, err := tools.InspectSite(ctx, args[0], nil, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	printJSON(report)
	return 0
}

func runProbe(ctx context.Context, args []string) int {
	fsFlags := flag.NewFlagSet("probe", flag.ContinueOnError)
	expr := fsFlags.String("expr", "", "CSS selector or JSONPath expression")
	respType := fsFlags.String("type", "html", "Response type: html or json")
	method := fsFlags.String("method", "GET", "HTTP method")
	limit := fsFlags.Int("limit", 5, "Max sample results")

	rawURL, rest := splitPositionalFirst(args)
	if err := fsFlags.Parse(rest); err != nil {
		return 1
	}
	if rawURL == "" && fsFlags.NArg() > 0 {
		rawURL = fsFlags.Arg(0)
	}
	if rawURL == "" || *expr == "" {
		fmt.Fprintln(os.Stderr, "Usage: pekodex probe <url> --expr <selector|jsonpath> [--type html|json]")
		return 1
	}

	res, err := tools.ProbeURL(ctx, rawURL, *expr, *respType, *method, nil, *limit, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	printJSON(res)
	return 0
}

func runTestLive(ctx context.Context, args []string) int {
	fsFlags := flag.NewFlagSet("test-live", flag.ContinueOnError)
	presetsDir := fsFlags.String("presets-dir", "", "Base directory for presets")
	lang := fsFlags.String("lang", "", "Language override")
	noImageHead := fsFlags.Bool("no-image-head", false, "Skip image HEAD check")
	asJSON := fsFlags.Bool("json", false, "Output raw JSON")

	target, rest := splitPositionalFirst(args)
	if err := fsFlags.Parse(rest); err != nil {
		return 1
	}
	if target == "" && fsFlags.NArg() > 0 {
		target = fsFlags.Arg(0)
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "Usage: pekodex test-live <manifest.json> [--lang <lang>] [--no-image-head] [--json]")
		return 1
	}

	report := tools.TestFileLive(ctx, target, *presetsDir, *lang, nil, !*noImageHead)
	if *asJSON {
		printJSON(report)
	} else {
		status := "FAILED"
		if report.Passed {
			status = "PASSED"
		}
		fmt.Printf("[%s] %s (%s) — %s\n", status, report.SourceName, report.SourceID, report.BaseURL)
		for _, s := range report.Steps {
			mark := "FAIL"
			detail := s.Error
			if s.OK {
				mark = "OK  "
				detail = s.Summary
			}
			fmt.Printf("  %s %-10s (%4dms) %s\n", mark, s.Step, s.ElapsedMs, detail)
		}
	}
	if !report.Passed {
		return 1
	}
	return 0
}

func runDoc(ctx context.Context, args []string) int {
	fsFlags := flag.NewFlagSet("doc", flag.ContinueOnError)
	presetsDir := fsFlags.String("presets-dir", "", "Base directory for presets")
	outPath := fsFlags.String("out", "", "Output Markdown file path")
	live := fsFlags.Bool("live", false, "Include live verification report in docs")
	lang := fsFlags.String("lang", "", "Language override for live verification")

	target, rest := splitPositionalFirst(args)
	if err := fsFlags.Parse(rest); err != nil {
		return 1
	}
	if target == "" && fsFlags.NArg() > 0 {
		target = fsFlags.Arg(0)
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "Usage: pekodex doc <manifest.json> [--out <file.md>] [--live]")
		return 1
	}

	var liveReport *tools.LiveTestReport
	if *live {
		liveReport = tools.TestFileLive(ctx, target, *presetsDir, *lang, nil, true)
	}
	md, err := tools.GenerateForFile(target, *outPath, *presetsDir, liveReport)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if *outPath != "" {
		fmt.Printf("Documentation written to %s\n", *outPath)
	} else {
		fmt.Print(md)
	}
	return 0
}

func runMCP(ctx context.Context, args []string) int {
	fsFlags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	sourcesDir := fsFlags.String("sources-dir", "sources", "Path to Pekodex sources directory")
	if err := fsFlags.Parse(args); err != nil {
		return 1
	}
	srv := mcp.NewServer(*sourcesDir, nil)
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "MCP server error: %v\n", err)
		return 1
	}
	return 0
}

// splitPositionalFirst allows flags after a leading positional argument (e.g. `pekodex test-live foo.json --lang pt-BR`).
func splitPositionalFirst(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

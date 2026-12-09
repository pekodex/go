package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	pekodex "github.com/pekodex/go"
)

// GenerateMarkdown renders concise Markdown documentation for a Pekodex source manifest.
func GenerateMarkdown(manifest *pekodex.SourceManifest, liveReport *LiveTestReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (`%s`)\n\n", manifest.Name, manifest.ID)
	fmt.Fprintf(&b, "- **Base URL:** `%s`\n", manifest.BaseURL)
	if len(manifest.Mirrors) > 0 {
		mirrors := make([]string, len(manifest.Mirrors))
		for i, m := range manifest.Mirrors {
			mirrors[i] = "`" + m + "`"
		}
		fmt.Fprintf(&b, "- **Mirrors:** %s\n", strings.Join(mirrors, ", "))
	}
	fmt.Fprintf(&b, "- **Idiomas:** %s\n", strings.Join(manifest.Languages, ", "))
	fmt.Fprintf(&b, "- **Classificação:** `%s`\n", manifest.ContentWarning)
	fmt.Fprintf(&b, "- **Rate limit:** %.1f req/s\n\n", manifest.HTTP.RateLimitPerSecond)

	b.WriteString("## Operações suportadas\n\n")
	b.WriteString("| Operação | Método | Tipo | Paginação |\n")
	b.WriteString("| --- | --- | --- | --- |\n")
	opNames := make([]string, 0, len(manifest.Operations))
	for k := range manifest.Operations {
		opNames = append(opNames, k)
	}
	sort.Strings(opNames)
	for _, name := range opNames {
		op := manifest.Operations[name]
		method := op.Method
		respType := op.ResponseType
		if op.DelegateTo != "" {
			method = fmt.Sprintf("delegate → `%s`", op.DelegateTo)
			respType = "-"
		}
		pag := "-"
		if op.Pagination != nil && op.Pagination.Enabled {
			pag = fmt.Sprintf("auto (max %d)", op.Pagination.MaxPages)
		} else if op.HasNextPage != "" || op.HasNextSelector != "" {
			pag = "manual"
		}
		fmt.Fprintf(&b, "| `%s` | %s | `%s` | %s |\n", name, method, respType, pag)
	}

	if len(manifest.ImageHeaders) > 0 {
		b.WriteString("\n## Headers de imagem\n\n")
		for _, rule := range manifest.ImageHeaders {
			hosts := "*"
			if len(rule.HostSuffixes) > 0 {
				hosts = strings.Join(rule.HostSuffixes, ", ")
			}
			var hdrs []string
			for k, v := range rule.Headers {
				hdrs = append(hdrs, fmt.Sprintf("`%s: %s`", k, v))
			}
			sort.Strings(hdrs)
			fmt.Fprintf(&b, "- **%s**: %s\n", hosts, strings.Join(hdrs, ", "))
		}
	}

	if len(manifest.Filters) > 0 {
		b.WriteString("\n## Filtros declarados\n\n")
		for _, f := range manifest.Filters {
			fmt.Fprintf(&b, "- `%s` (%s): %s\n", f.ID, f.Type, f.Label)
		}
	}

	if liveReport != nil {
		statusLabel := "FALHOU"
		if liveReport.Passed {
			statusLabel = "PASSOU"
		}
		fmt.Fprintf(&b, "\n## Última verificação ao vivo\n\nStatus geral: **%s**\n\n", statusLabel)
		b.WriteString("| Etapa | Status | Tempo | Resumo |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for _, s := range liveReport.Steps {
			st := "FAIL"
			detail := s.Error
			if s.OK {
				st = "OK"
				detail = s.Summary
			}
			fmt.Fprintf(&b, "| `%s` | %s | %dms | %s |\n", s.Step, st, s.ElapsedMs, detail)
		}
	}

	return b.String()
}

// GenerateForFile loads a manifest file, renders Markdown, and optionally writes outputPath.
func GenerateForFile(manifestPath, outputPath, presetsDir string, liveReport *LiveTestReport) (string, error) {
	manifest, err := pekodex.LoadFile(manifestPath, presetsDir)
	if err != nil {
		return "", err
	}
	md := GenerateMarkdown(manifest, liveReport)
	if outputPath != "" {
		if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(outputPath, []byte(md), 0o644); err != nil {
			return "", err
		}
	}
	return md, nil
}

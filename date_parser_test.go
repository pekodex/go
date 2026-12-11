package pekodex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseDateMatchesSpecVectors(t *testing.T) {
	specDir := os.Getenv("PEKODEX_SPEC_DIR")
	if specDir == "" {
		specDir = filepath.Join("..", "spec")
	}
	raw, err := os.ReadFile(filepath.Join(specDir, "v1", "client_contract.json"))
	if err != nil {
		t.Fatalf("read client_contract.json: %v", err)
	}
	var doc struct {
		DateParsing struct {
			Vectors []struct {
				Name         string `json:"name"`
				Input        string `json:"input"`
				ExpectedDate string `json:"expectedDate"`
			} `json:"vectors"`
		} `json:"dateParsing"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal client_contract.json: %v", err)
	}
	if len(doc.DateParsing.Vectors) == 0 {
		t.Fatalf("expected dateParsing vectors in client_contract.json")
	}
	for _, v := range doc.DateParsing.Vectors {
		got := ParseDate(v.Input)
		if got == nil {
			t.Fatalf("vector %s (%q) returned nil", v.Name, v.Input)
		}
		if formatted := got.UTC().Format("2006-01-02"); formatted != v.ExpectedDate {
			t.Fatalf("vector %s (%q) = %s, want %s", v.Name, v.Input, formatted, v.ExpectedDate)
		}
	}
}

func TestParseDateMultilingualRelativeAndEdgeCases(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		input string
		order string
		want  time.Time
	}{
		{"today", "dmy", time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)},
		{"hoje", "dmy", time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)},
		{"вчера", "dmy", time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)},
		{"5m ago", "dmy", now.Add(-5 * time.Minute)},
		{"há 3 horas", "dmy", now.Add(-3 * time.Hour)},
		{"2 dias atrás", "dmy", now.Add(-48 * time.Hour)},
		{"hace 4 días", "dmy", now.Add(-96 * time.Hour)},
		{"il y a 2 semaines", "dmy", now.Add(-14 * 24 * time.Hour)},
		{"vor 3 Stunden", "dmy", now.Add(-3 * time.Hour)},
		{"5 giorni fa", "dmy", now.Add(-5 * 24 * time.Hour)},
		{"2 часа назад", "dmy", now.Add(-2 * time.Hour)},
		{"03/04/2025", "dmy", time.Date(2025, 4, 3, 0, 0, 0, 0, time.UTC)},
		{"03/04/2025", "mdy", time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)},
		{"May 19, 2025 2:15 PM", "dmy", time.Date(2025, 5, 19, 14, 15, 0, 0, time.UTC)},
	}

	for _, tt := range tests {
		got := ParseDateWithOptions(tt.input, tt.order, now)
		if got == nil {
			t.Fatalf("ParseDateWithOptions(%q, %q) returned nil", tt.input, tt.order)
		}
		if !got.Equal(tt.want) {
			t.Fatalf("ParseDateWithOptions(%q, %q) = %s, want %s", tt.input, tt.order, got.Format(time.RFC3339), tt.want.Format(time.RFC3339))
		}
	}

	for _, invalid := range []string{"", "Desconhecido", "2025-02-30", "31/02/2025", "Feb 30, 2025"} {
		if got := ParseDate(invalid); got != nil {
			t.Fatalf("expected nil for %q, got %s", invalid, got.Format(time.RFC3339))
		}
	}
}

package pekodex

import (
	"strings"
	"time"
)

// MangaStatus represents normalized publication status values.
type MangaStatus string

const (
	StatusUnknown   MangaStatus = "UNKNOWN"
	StatusOngoing   MangaStatus = "ONGOING"
	StatusCompleted MangaStatus = "COMPLETED"
	StatusOnHiatus  MangaStatus = "ON_HIATUS"
	StatusCancelled MangaStatus = "CANCELLED"
)

// NormalizeMangaStatus maps raw status strings to a canonical MangaStatus.
func NormalizeMangaStatus(raw string) MangaStatus {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "ONGOING":
		return StatusOngoing
	case "COMPLETED":
		return StatusCompleted
	case "ON_HIATUS", "HIATUS", "ONHIATUS":
		return StatusOnHiatus
	case "CANCELLED", "CANCELED":
		return StatusCancelled
	default:
		return StatusUnknown
	}
}

// Manga represents a normalized manga record returned by Pekodex operations.
type Manga struct {
	URL          string         `json:"url"`
	ID           string         `json:"id,omitempty"`
	Title        string         `json:"title"`
	SourceID     string         `json:"sourceId"`
	Language     string         `json:"language,omitempty"`
	ThumbnailURL string         `json:"thumbnailUrl,omitempty"`
	Synopsis     string         `json:"synopsis,omitempty"`
	Authors      []string       `json:"authors,omitempty"`
	Artists      []string       `json:"artists,omitempty"`
	Genres       []string       `json:"genres,omitempty"`
	AltTitles    []string       `json:"altTitles,omitempty"`
	Status       MangaStatus    `json:"status"`
	Rating       *float64       `json:"rating,omitempty"`
	RatingCount  *int           `json:"ratingCount,omitempty"`
	SourceURL    string         `json:"sourceUrl,omitempty"`
	Memo         map[string]any `json:"memo,omitempty"`
}

func (m Manga) ToContextMap() map[string]any {
	memo := map[string]any{}
	for k, v := range m.Memo {
		memo[k] = v
	}
	return map[string]any{
		"url":          m.URL,
		"id":           m.ID,
		"title":        m.Title,
		"sourceId":     m.SourceID,
		"language":     m.Language,
		"thumbnailUrl": m.ThumbnailURL,
		"sourceUrl":    m.SourceURL,
		"memo":         memo,
	}
}

// Chapter represents a normalized chapter entry.
type Chapter struct {
	URL        string         `json:"url"`
	ID         string         `json:"id,omitempty"`
	Name       string         `json:"name"`
	SourceID   string         `json:"sourceId"`
	Number     *float64       `json:"number,omitempty"`
	Volume     *float64       `json:"volume,omitempty"`
	Scanlator  string         `json:"scanlator,omitempty"`
	Language   string         `json:"language,omitempty"`
	UploadedAt *time.Time     `json:"uploadedAt,omitempty"`
	SourceURL  string         `json:"sourceUrl,omitempty"`
	Memo       map[string]any `json:"memo,omitempty"`
}

func (c Chapter) ToContextMap() map[string]any {
	memo := map[string]any{}
	for k, v := range c.Memo {
		memo[k] = v
	}
	return map[string]any{
		"url":       c.URL,
		"id":        c.ID,
		"name":      c.Name,
		"sourceId":  c.SourceID,
		"language":  c.Language,
		"scanlator": c.Scanlator,
		"memo":      memo,
	}
}

// Page represents a single reader page image and any required HTTP headers.
type Page struct {
	Index    int               `json:"index"`
	ImageURL string            `json:"imageUrl"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// MangasPage holds a paginated list of manga results.
type MangasPage struct {
	Items       []Manga `json:"items"`
	HasNextPage bool    `json:"hasNextPage"`
	Page        int     `json:"page"`
	NextCursor  string  `json:"nextCursor,omitempty"`
}

// SearchOptions configures popular/latest/search requests.
type SearchOptions struct {
	Page         int
	Cursor       string
	Language     string
	SortBy       string
	SortOrder    string
	Selects      map[string]any
	Flags        map[string]bool
	IncludedTags []string
	ExcludedTags []string
	Preferences  map[string]any
}

// FilterOption represents a selectable filter value.
type FilterOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// FilterDefinition describes a declarative source filter.
type FilterDefinition struct {
	ID               string         `json:"id"`
	Label            string         `json:"label"`
	Type             string         `json:"type"`
	DefaultValue     any            `json:"default,omitempty"`
	DefaultAscending bool           `json:"defaultAscending,omitempty"`
	Options          []FilterOption `json:"options,omitempty"`
}

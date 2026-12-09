package pekodex

import "fmt"

// ManifestError indicates an invalid or unresolvable Pekodex manifest.
type ManifestError struct {
	SourceID string
	Message  string
	Cause    error
}

func (e *ManifestError) Error() string {
	if e.SourceID != "" {
		return fmt.Sprintf("pekodex manifest error (%s): %s", e.SourceID, e.Message)
	}
	return fmt.Sprintf("pekodex manifest error: %s", e.Message)
}

func (e *ManifestError) Unwrap() error { return e.Cause }

// OperationNotSupportedError indicates a manifest does not define the requested operation.
type OperationNotSupportedError struct {
	SourceID  string
	Operation string
}

func (e *OperationNotSupportedError) Error() string {
	return fmt.Sprintf("peko: source %q does not support operation %q", e.SourceID, e.Operation)
}

// ExtractionError indicates a response failed to parse or extract expected fields.
type ExtractionError struct {
	Message string
	Cause   error
}

func (e *ExtractionError) Error() string { return "pekodex extraction error: " + e.Message }
func (e *ExtractionError) Unwrap() error { return e.Cause }

// HTTPError indicates a non-2xx HTTP status or network transport failure.
type HTTPError struct {
	StatusCode int
	URL        string
	Message    string
	Cause      error
}

func (e *HTTPError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("pekodex http error (%d) for %s: %s", e.StatusCode, e.URL, e.Message)
	}
	return fmt.Sprintf("pekodex http error for %s: %s", e.URL, e.Message)
}

func (e *HTTPError) Unwrap() error { return e.Cause }

// WAFError indicates a Cloudflare, DDoS-Guard, or similar challenge blocked the request.
type WAFError struct {
	StatusCode int
	Provider   string
	URL        string
}

func (e *WAFError) Error() string {
	return fmt.Sprintf("peko waf blocked (%s, HTTP %d) at %s", e.Provider, e.StatusCode, e.URL)
}

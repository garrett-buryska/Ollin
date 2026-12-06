package apps

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

//go:embed catalog.json
var bundledCatalogJSON []byte

// CatalogEntry represents an App listed in the official Catalog.
type CatalogEntry struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Image       string `json:"image,omitempty"`
	ManifestURL string `json:"manifest_url"`
	Category    string `json:"category,omitempty"`
	Icon        string `json:"icon"`
}

// CatalogIndex wraps the entries array in catalog.json.
type CatalogIndex struct {
	Entries []CatalogEntry `json:"entries"`
}

// LoadCatalog returns the configured Catalog (from HTTP URL or local file) or falls back to the bundled catalog.json.
func (m *Manager) LoadCatalog(ctx context.Context) ([]CatalogEntry, error) {
	raw := bundledCatalogJSON
	if src := strings.TrimSpace(m.cfg.CatalogURL); src != "" {
		var err error
		raw, err = m.readCatalogSource(ctx, src)
		if err != nil {
			return nil, err
		}
	}

	var index CatalogIndex
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, fmt.Errorf("parse catalog JSON: %w", err)
	}
	if index.Entries == nil {
		index.Entries = []CatalogEntry{}
	}
	for i, entry := range index.Entries {
		icon, err := validateAppRelativeIconPath(entry.Icon)
		if err != nil {
			return nil, fmt.Errorf("catalog entry %q: %w", entry.Slug, err)
		}
		index.Entries[i].Icon = icon
	}
	return index.Entries, nil
}

func (m *Manager) readCatalogSource(ctx context.Context, src string) ([]byte, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		data, _, err := m.fetchURLBytes(ctx, src, 2<<20)
		return data, err
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return nil, fmt.Errorf("read catalog file: %w", err)
	}
	return data, nil
}

func (m *Manager) fetchURLBytes(ctx context.Context, targetURL string, maxBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch %s: %w", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("fetch %s: status %d", targetURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read %s: %w", targetURL, err)
	}
	return data, resp.StatusCode, nil
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

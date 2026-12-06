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
	Icon        string `json:"icon,omitempty"`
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
	return index.Entries, nil
}

func (m *Manager) readCatalogSource(ctx context.Context, src string) ([]byte, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		client := m.httpClient()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			return nil, fmt.Errorf("build catalog request: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch catalog: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("fetch catalog: status %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return nil, fmt.Errorf("read catalog file: %w", err)
	}
	return data, nil
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

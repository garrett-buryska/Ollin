package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const defaultGitHubRawBaseURL = "https://raw.githubusercontent.com"

// ManifestEnvVar describes a declared environment variable in ollin-app.json.
type ManifestEnvVar struct {
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Default     string `json:"default,omitempty"`
}

// Manifest represents a validated ollin-app.json App Manifest.
type Manifest struct {
	Slug        string                    `json:"slug"`
	Name        string                    `json:"name"`
	Description string                    `json:"description,omitempty"`
	Version     string                    `json:"version"`
	Image       string                    `json:"image"`
	Port        int                       `json:"port"`
	Healthcheck string                    `json:"healthcheck,omitempty"`
	Database    string                    `json:"database,omitempty"`
	AuthMode    AuthMode                  `json:"auth_mode,omitempty"`
	Volumes     []string                  `json:"volumes,omitempty"`
	Env         map[string]ManifestEnvVar `json:"env,omitempty"`
	Icon        string                    `json:"icon,omitempty"`
}

// ResolveAndFetchManifest resolves a direct ollin-app.json URL or GitHub repository URL,
// fetches the manifest, and validates all fields.
func (m *Manager) ResolveAndFetchManifest(ctx context.Context, rawURL string) (Manifest, string, error) {
	candidates, err := m.candidateManifestURLs(rawURL)
	if err != nil {
		return Manifest{}, "", fmt.Errorf("%w: %v", errValidation, err)
	}

	var lastStatus int
	var lastErr error
	for _, candidate := range candidates {
		body, status, fetchErr := m.fetchManifestBytes(ctx, candidate)
		if fetchErr != nil {
			lastErr = fetchErr
			lastStatus = status
			if status == http.StatusNotFound {
				continue
			}
			return Manifest{}, "", fmt.Errorf("%w: %v", errOrchestration, fetchErr)
		}

		var manifest Manifest
		if err := json.Unmarshal(body, &manifest); err != nil {
			return Manifest{}, "", fmt.Errorf("%w: invalid ollin-app.json: %v", errValidation, err)
		}
		norm, err := ValidateManifest(manifest)
		if err != nil {
			return Manifest{}, "", fmt.Errorf("%w: %v", errValidation, err)
		}
		return norm, candidate, nil
	}

	if lastStatus == http.StatusNotFound {
		return Manifest{}, "", fmt.Errorf("%w: ollin-app.json not found at %s", errValidation, rawURL)
	}
	if lastErr != nil {
		return Manifest{}, "", fmt.Errorf("%w: %v", errOrchestration, lastErr)
	}
	return Manifest{}, "", fmt.Errorf("%w: unable to resolve manifest URL", errValidation)
}

func (m *Manager) candidateManifestURLs(rawURL string) ([]string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("manifest url is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("manifest url must be an http or https URL")
	}

	host := strings.ToLower(parsed.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return []string{trimmed}, nil
	}

	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("github repository URL must include owner and repository")
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")

	rawBase := strings.TrimRight(m.GitHubRawBaseURL, "/")
	if rawBase == "" {
		rawBase = defaultGitHubRawBaseURL
	}

	if len(parts) >= 4 && (parts[2] == "tree" || parts[2] == "blob") {
		branch := parts[3]
		subPath := "ollin-app.json"
		if parts[2] == "blob" && len(parts) > 4 {
			subPath = strings.Join(parts[4:], "/")
		} else if parts[2] == "tree" && len(parts) > 4 {
			subPath = strings.Join(parts[4:], "/") + "/ollin-app.json"
		}
		return []string{fmt.Sprintf("%s/%s/%s/%s/%s", rawBase, owner, repo, branch, subPath)}, nil
	}

	return []string{
		fmt.Sprintf("%s/%s/%s/main/ollin-app.json", rawBase, owner, repo),
		fmt.Sprintf("%s/%s/%s/master/ollin-app.json", rawBase, owner, repo),
	}, nil
}

func (m *Manager) fetchManifestBytes(ctx context.Context, targetURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build manifest request: %w", err)
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch manifest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("fetch manifest: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read manifest: %w", err)
	}
	return data, resp.StatusCode, nil
}

// ValidateManifest validates and normalizes an App Manifest's fields.
func ValidateManifest(in Manifest) (Manifest, error) {
	slug, err := validateSubdomainSlug(in.Slug, "slug")
	if err != nil {
		return Manifest{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Manifest{}, errors.New("name is required")
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		return Manifest{}, errors.New("version is required")
	}
	image := strings.TrimSpace(in.Image)
	if image == "" {
		return Manifest{}, errors.New("image is required")
	}
	if in.Port < 1 || in.Port > 65535 {
		return Manifest{}, errors.New("port must be between 1 and 65535")
	}

	healthcheck := strings.TrimSpace(in.Healthcheck)
	if healthcheck != "" && !strings.HasPrefix(healthcheck, "/") {
		return Manifest{}, errors.New("healthcheck must start with '/'")
	}

	dbType, err := normalizeDatabaseType(in.Database)
	if err != nil {
		return Manifest{}, err
	}

	authMode, err := normalizeAuthMode(in.AuthMode, AuthModeHeaders)
	if err != nil {
		return Manifest{}, err
	}

	volumes, err := normalizeVolumes(in.Volumes)
	if err != nil {
		return Manifest{}, err
	}

	env := make(map[string]ManifestEnvVar, len(in.Env))
	for k, spec := range in.Env {
		key := strings.TrimSpace(k)
		if key == "" || strings.Contains(key, "=") {
			return Manifest{}, fmt.Errorf("invalid env key %q", k)
		}
		env[key] = ManifestEnvVar{
			Description: strings.TrimSpace(spec.Description),
			Required:    spec.Required,
			Secret:      spec.Secret,
			Default:     spec.Default,
		}
	}

	return Manifest{
		Slug:        slug,
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Version:     version,
		Image:       image,
		Port:        in.Port,
		Healthcheck: healthcheck,
		Database:    dbType,
		AuthMode:    authMode,
		Volumes:     volumes,
		Env:         env,
		Icon:        strings.TrimSpace(in.Icon),
	}, nil
}

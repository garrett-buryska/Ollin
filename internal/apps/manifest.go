package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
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
	Icon        string                    `json:"icon"`
	Healthcheck string                    `json:"healthcheck,omitempty"`
	Database    string                    `json:"database,omitempty"`
	AuthMode    AuthMode                  `json:"auth_mode,omitempty"`
	Volumes     []string                  `json:"volumes,omitempty"`
	Env         map[string]ManifestEnvVar `json:"env,omitempty"`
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
		body, status, fetchErr := m.fetchURLBytes(ctx, candidate, 1<<20)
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
	icon, err := validateAppRelativeIconPath(in.Icon)
	if err != nil {
		return Manifest{}, err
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
		Icon:        icon,
		Healthcheck: healthcheck,
		Database:    dbType,
		AuthMode:    authMode,
		Volumes:     volumes,
		Env:         env,
	}, nil
}

var allowedIconExts = map[string]bool{
	".svg":  true,
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
	".gif":  true,
	".ico":  true,
	".avif": true,
}

func validateAppRelativeIconPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("icon is required")
	}
	if !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return "", errors.New("icon must be an App-relative path starting with '/'")
	}
	if strings.ContainsAny(trimmed, "\\ \t\r\n") {
		return "", errors.New("icon must be a valid App-relative image path")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "", errors.New("icon must be an App-relative path starting with '/'")
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == "." || seg == ".." {
			return "", errors.New("icon path must not contain '.' or '..' segments")
		}
	}
	ext := strings.ToLower(path.Ext(parsed.Path))
	if !allowedIconExts[ext] {
		return "", errors.New("icon must reference an image file (.svg, .png, .jpg, .jpeg, .webp, .gif, .ico, .avif)")
	}
	return trimmed, nil
}

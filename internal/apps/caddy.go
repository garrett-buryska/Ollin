package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CaddyRoute describes a virtual host route in Caddy protected by Ollin forward_auth.
type CaddyRoute struct {
	ID             string
	Host           string
	Upstream       string
	AuthMode       AuthMode
	InjectLauncher bool
}

// CaddyClient abstracts host Caddy Admin API route management.
type CaddyClient interface {
	UpsertAppRoute(ctx context.Context, route CaddyRoute) error
	RemoveAppRoute(ctx context.Context, routeID string) error
}

// HTTPCaddyClient manages Caddy routes via the Caddy Admin HTTP API.
type HTTPCaddyClient struct {
	client        *http.Client
	adminURL      string
	ollinUpstream string
}

// NewHTTPCaddyClient constructs a CaddyClient targeting adminURL (e.g. http://host.docker.internal:2019).
func NewHTTPCaddyClient(adminURL, ollinUpstream string) *HTTPCaddyClient {
	return NewHTTPCaddyClientWithHTTP(http.DefaultClient, adminURL, ollinUpstream)
}

// NewHTTPCaddyClientWithHTTP constructs a CaddyClient with a custom HTTP client.
func NewHTTPCaddyClientWithHTTP(client *http.Client, adminURL, ollinUpstream string) *HTTPCaddyClient {
	if ollinUpstream == "" {
		ollinUpstream = "127.0.0.1:8080"
	}
	return &HTTPCaddyClient{
		client:        client,
		adminURL:      strings.TrimRight(adminURL, "/"),
		ollinUpstream: ollinUpstream,
	}
}

// UpsertAppRoute idempotently creates or updates a Caddy route with ollin_forward_auth.
func (c *HTTPCaddyClient) UpsertAppRoute(ctx context.Context, route CaddyRoute) error {
	payload := buildCaddyRouteJSON(route, c.ollinUpstream)
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	patchURL := c.adminURL + "/id/" + url.PathEscape(route.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, patchURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("caddy patch route %s: %w", route.ID, err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("caddy patch route %s: status %d", route.ID, resp.StatusCode)
	}

	postURL := c.adminURL + "/config/apps/http/servers/srv0/routes"
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, postURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	postReq.Header.Set("Content-Type", "application/json")

	postResp, err := c.client.Do(postReq)
	if err != nil {
		return fmt.Errorf("caddy create route %s: %w", route.ID, err)
	}
	defer func() { _ = postResp.Body.Close() }()

	if postResp.StatusCode >= 400 {
		return fmt.Errorf("caddy create route %s: status %d: %s", route.ID, postResp.StatusCode, readErrorBody(postResp.Body))
	}
	return nil
}

// RemoveAppRoute deletes a Caddy route by ID, ignoring 404.
func (c *HTTPCaddyClient) RemoveAppRoute(ctx context.Context, routeID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.adminURL+"/id/"+url.PathEscape(routeID), nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("caddy delete route %s: %w", routeID, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("caddy delete route %s: status %d: %s", routeID, resp.StatusCode, readErrorBody(resp.Body))
}

func buildCaddyRouteJSON(route CaddyRoute, ollinUpstream string) map[string]any {
	okRoutes := []map[string]any{}
	if route.AuthMode != AuthModeProxyOnly {
		okRoutes = []map[string]any{
			{
				"handle": []map[string]any{
					{
						"handler": "headers",
						"request": map[string]any{
							"set": map[string][]string{
								// Caddy v2.6's {http.reverse_proxy.header.*} lookup is case-sensitive against canonicalized http.Header keys.
								"X-Ollin-Member-Id": {"{http.reverse_proxy.header.X-Ollin-Member-Id}"},
								"X-Ollin-Username":  {"{http.reverse_proxy.header.X-Ollin-Username}"},
								"X-Ollin-Role":      {"{http.reverse_proxy.header.X-Ollin-Role}"},
							},
						},
					},
				},
			},
		}
	}

	return map[string]any{
		"@id":      route.ID,
		"terminal": true,
		"match": []map[string]any{
			{"host": []string{route.Host}},
		},
		"handle": []map[string]any{
			{
				"handler": "reverse_proxy",
				"upstreams": []map[string]string{
					{"dial": ollinUpstream},
				},
				"rewrite": map[string]string{
					"method": "GET",
					"uri":    "/api/auth/verify",
				},
				"headers": map[string]any{
					"request": map[string]any{
						"set": map[string][]string{
							"X-Forwarded-Method": {"{http.request.method}"},
							"X-Forwarded-Uri":    {"{http.request.uri}"},
							"X-Forwarded-Host":   {"{http.request.host}"},
							"X-Forwarded-Proto":  {"{http.request.header.X-Forwarded-Proto}"},
						},
					},
				},
				"handle_response": []map[string]any{
					{
						"match":  map[string]any{"status_code": []int{2}},
						"routes": okRoutes,
					},
				},
			},
			{
				"handler": "reverse_proxy",
				"upstreams": []map[string]string{
					{"dial": appUpstreamDial(route, ollinUpstream)},
				},
			},
		},
	}
}

func appUpstreamDial(route CaddyRoute, ollinUpstream string) string {
	if route.InjectLauncher {
		return ollinUpstream
	}
	return route.Upstream
}

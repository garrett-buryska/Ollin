package apps

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ContainerSpec defines the Docker container configuration for an attached App.
type ContainerSpec struct {
	Name          string
	Image         string
	HostPort      int
	ContainerPort int
	Env           []string
	Binds         []string
}

// DockerClient abstracts Docker Engine container lifecycle operations.
type DockerClient interface {
	PullImage(ctx context.Context, image string) error
	CreateContainer(ctx context.Context, spec ContainerSpec) (string, error)
	StartContainer(ctx context.Context, containerID string) error
	StopContainer(ctx context.Context, containerID string) error
	RemoveContainer(ctx context.Context, containerID string) error
	RemoveVolume(ctx context.Context, volumeName string) error
}

// HTTPDockerClient talks to the Docker Engine API over a Unix socket or HTTP endpoint.
type HTTPDockerClient struct {
	client  *http.Client
	baseURL string
}

// NewHTTPDockerClient constructs a DockerClient targeting the given Unix socket path.
func NewHTTPDockerClient(socketPath string) *HTTPDockerClient {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		},
	}
	return &HTTPDockerClient{
		client:  &http.Client{Transport: transport},
		baseURL: "http://localhost",
	}
}

// NewHTTPDockerClientWithHTTP constructs a DockerClient with a custom HTTP client and base URL.
func NewHTTPDockerClientWithHTTP(client *http.Client, baseURL string) *HTTPDockerClient {
	return &HTTPDockerClient{
		client:  client,
		baseURL: strings.TrimRight(baseURL, "/"),
	}
}

// PullImage pulls an OCI image from its registry.
func (c *HTTPDockerClient) PullImage(ctx context.Context, image string) error {
	endpoint := c.baseURL + "/images/create?fromImage=" + url.QueryEscape(image)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("docker pull %s: %w", image, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("docker pull %s: status %d: %s", image, resp.StatusCode, readErrorBody(resp.Body))
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		var event struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err == nil {
			if event.Error != "" {
				return fmt.Errorf("docker pull %s: %s", image, event.Error)
			}
			if event.ErrorDetail.Message != "" {
				return fmt.Errorf("docker pull %s: %s", image, event.ErrorDetail.Message)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("docker pull %s stream: %w", image, err)
	}
	return nil
}

// CreateContainer creates a container bound strictly to 127.0.0.1:<HostPort>.
func (c *HTTPDockerClient) CreateContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	portKey := fmt.Sprintf("%d/tcp", spec.ContainerPort)
	payload := map[string]any{
		"Image": spec.Image,
		"Env":   spec.Env,
		"ExposedPorts": map[string]any{
			portKey: map[string]any{},
		},
		"HostConfig": map[string]any{
			"PortBindings": map[string]any{
				portKey: []map[string]string{
					{
						"HostIp":   "127.0.0.1",
						"HostPort": strconv.Itoa(spec.HostPort),
					},
				},
			},
			"Binds":         spec.Binds,
			"ExtraHosts":    []string{"host.docker.internal:host-gateway"},
			"RestartPolicy": map[string]string{"Name": "unless-stopped"},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	endpoint := c.baseURL + "/containers/create"
	if spec.Name != "" {
		endpoint += "?name=" + url.QueryEscape(spec.Name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("docker create container: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("docker create container: status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var result struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil || result.ID == "" {
		return "", fmt.Errorf("docker create container: invalid response: %s", strings.TrimSpace(string(respBody)))
	}
	return result.ID, nil
}

// StartContainer starts an existing Docker container.
func (c *HTTPDockerClient) StartContainer(ctx context.Context, containerID string) error {
	return c.postAction(ctx, "/containers/"+url.PathEscape(containerID)+"/start", "start")
}

// StopContainer stops a running Docker container, ignoring 404/304.
func (c *HTTPDockerClient) StopContainer(ctx context.Context, containerID string) error {
	return c.postAction(ctx, "/containers/"+url.PathEscape(containerID)+"/stop", "stop")
}

// RemoveContainer force-removes a Docker container, ignoring 404.
func (c *HTTPDockerClient) RemoveContainer(ctx context.Context, containerID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/containers/"+url.PathEscape(containerID)+"?force=true", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("docker remove container: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("docker remove container: status %d: %s", resp.StatusCode, readErrorBody(resp.Body))
}

// RemoveVolume force-removes a named Docker volume, ignoring 404.
func (c *HTTPDockerClient) RemoveVolume(ctx context.Context, volumeName string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/volumes/"+url.PathEscape(volumeName)+"?force=true", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("docker remove volume: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("docker remove volume: status %d: %s", resp.StatusCode, readErrorBody(resp.Body))
}

func (c *HTTPDockerClient) postAction(ctx context.Context, path, action string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("docker %s container: %w", action, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		return nil
	}
	if action == "stop" && resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("docker %s container: status %d: %s", action, resp.StatusCode, readErrorBody(resp.Body))
	}
	return nil
}

func readErrorBody(r io.Reader) string {
	msg, _ := io.ReadAll(io.LimitReader(r, 4096))
	return strings.TrimSpace(string(msg))
}

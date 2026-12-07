package apps_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/garrett-buryska/ollin/internal/apps"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func handlerClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestHTTPDockerClientLifecycle(t *testing.T) {
	var requests []string
	var createPayload map[string]any

	httpClient := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/images/create"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"Pulling from library/nginx"}` + "\n" + `{"status":"Pull complete"}` + "\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &createPayload)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"container-123"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/containers/container-123/start":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/containers/container-123/stop":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/container-123":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/volumes/app_data":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	client := apps.NewHTTPDockerClientWithHTTP(httpClient, "http://docker.local")
	ctx := context.Background()

	if err := client.PullImage(ctx, "nginx:alpine"); err != nil {
		t.Fatalf("PullImage: %v", err)
	}

	id, err := client.CreateContainer(ctx, apps.ContainerSpec{
		Name:          "ollin-app-demo",
		Image:         "nginx:alpine",
		HostPort:      8081,
		ContainerPort: 80,
		Env:           []string{"FOO=bar"},
		Binds:         []string{"/host/data:/data"},
		Network:       "ollin_net",
	})
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if id != "container-123" {
		t.Fatalf("container id = %q, want container-123", id)
	}

	if err := client.StartContainer(ctx, id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	if err := client.StopContainer(ctx, id); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	if err := client.RemoveContainer(ctx, id); err != nil {
		t.Fatalf("RemoveContainer: %v", err)
	}
	if err := client.RemoveVolume(ctx, "app_data"); err != nil {
		t.Fatalf("RemoveVolume: %v", err)
	}

	if len(requests) != 6 {
		t.Fatalf("requests = %v, want 6 calls", requests)
	}
	hostCfg, _ := createPayload["HostConfig"].(map[string]any)
	portBindings, _ := hostCfg["PortBindings"].(map[string]any)
	bindings, _ := portBindings["80/tcp"].([]any)
	if len(bindings) != 1 {
		t.Fatalf("port bindings = %v, want 1 binding for 80/tcp", portBindings)
	}
	binding := bindings[0].(map[string]any)
	if binding["HostIp"] != "127.0.0.1" || binding["HostPort"] != "8081" {
		t.Fatalf("binding = %v, want 127.0.0.1:8081", binding)
	}
	if hostCfg["NetworkMode"] != "ollin_net" {
		t.Fatalf("NetworkMode = %v, want ollin_net so Apps can resolve postgres by service name", hostCfg["NetworkMode"])
	}
}

func TestHTTPDockerClientPullStreamError(t *testing.T) {
	httpClient := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"error":"manifest unknown"}` + "\n"))
	}))

	client := apps.NewHTTPDockerClientWithHTTP(httpClient, "http://docker.local")
	if err := client.PullImage(context.Background(), "bad/image:latest"); err == nil {
		t.Fatal("expected error from pull stream error payload, got nil")
	}
}

func TestHTTPDockerClientRestartInspectLogs(t *testing.T) {
	var requests []string

	// Build a multiplexed Docker log stream: [stream_type, 0, 0, 0, len_be_32] + payload.
	line1 := []byte("hello stdout\n")
	line2 := []byte("hello stderr\n")
	var logStream []byte
	logStream = append(logStream, 1, 0, 0, 0, 0, 0, 0, byte(len(line1)))
	logStream = append(logStream, line1...)
	logStream = append(logStream, 2, 0, 0, 0, 0, 0, 0, byte(len(line2)))
	logStream = append(logStream, line2...)

	httpClient := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/ctr-1/restart":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/containers/ctr-1/json":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Image":"sha256:old-digest-123","State":{"Status":"running","Running":true,"ExitCode":0,"StartedAt":"2026-12-06T00:00:00Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/containers/ctr-1/logs":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(logStream)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	client := apps.NewHTTPDockerClientWithHTTP(httpClient, "http://docker.local")
	ctx := context.Background()

	if err := client.RestartContainer(ctx, "ctr-1"); err != nil {
		t.Fatalf("RestartContainer: %v", err)
	}

	status, err := client.InspectContainer(ctx, "ctr-1")
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}
	if status.State != "running" || !status.Running || status.ExitCode != 0 || status.StartedAt != "2026-12-06T00:00:00Z" || status.Image != "sha256:old-digest-123" {
		t.Fatalf("status = %+v", status)
	}

	logs, err := client.ContainerLogs(ctx, "ctr-1", 50)
	if err != nil {
		t.Fatalf("ContainerLogs: %v", err)
	}
	if logs != "hello stdout\nhello stderr\n" {
		t.Fatalf("logs = %q, want %q", logs, "hello stdout\nhello stderr\n")
	}

	if len(requests) != 3 {
		t.Fatalf("requests = %v, want 3 calls", requests)
	}
	if !strings.Contains(requests[2], "tail=50") {
		t.Fatalf("logs request = %q, expected tail=50", requests[2])
	}
}

func TestHTTPDockerClientInspectImage(t *testing.T) {
	httpClient := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/images/ghcr.io/example/app:latest/json":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:abc123","RepoDigests":["ghcr.io/example/app@sha256:deadbeef"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	client := apps.NewHTTPDockerClientWithHTTP(httpClient, "http://docker.local")
	info, err := client.InspectImage(context.Background(), "ghcr.io/example/app:latest")
	if err != nil {
		t.Fatalf("InspectImage: %v", err)
	}
	if info.ID != "sha256:abc123" {
		t.Fatalf("ID = %q, want sha256:abc123", info.ID)
	}
	if len(info.RepoDigests) != 1 || info.RepoDigests[0] != "ghcr.io/example/app@sha256:deadbeef" {
		t.Fatalf("RepoDigests = %v, want [ghcr.io/example/app@sha256:deadbeef]", info.RepoDigests)
	}
}

func TestHTTPCaddyClientUpsertIdempotent(t *testing.T) {
	exists := false
	var lastRoute map[string]any

	httpClient := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/id/ollin_app_demo":
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &lastRoute)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/config/apps/http/servers/srv0/routes":
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &lastRoute)
			exists = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && r.URL.Path == "/id/ollin_app_demo":
			exists = false
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	client := apps.NewHTTPCaddyClientWithHTTP(httpClient, "http://caddy.local", "127.0.0.1:8080")
	route := apps.CaddyRoute{
		ID:       "ollin_app_demo",
		Host:     "demo.example.com",
		Upstream: "127.0.0.1:8081",
	}

	// First upsert: PATCH 404 -> POST creates route.
	if err := client.UpsertAppRoute(context.Background(), route); err != nil {
		t.Fatalf("first UpsertAppRoute: %v", err)
	}
	if !exists {
		t.Fatal("expected route to be created on first upsert")
	}

	// Second upsert (e.g., startup reconciliation): PATCH 200 updates in place.
	route.Upstream = "127.0.0.1:8082"
	if err := client.UpsertAppRoute(context.Background(), route); err != nil {
		t.Fatalf("second UpsertAppRoute: %v", err)
	}
	if lastRoute["@id"] != "ollin_app_demo" {
		t.Fatalf("@id = %v, want ollin_app_demo", lastRoute["@id"])
	}
	handleList, _ := lastRoute["handle"].([]any)
	authProxy, _ := handleList[0].(map[string]any)
	handleResp, _ := authProxy["handle_response"].([]any)
	respEntry, _ := handleResp[0].(map[string]any)
	okRoutes, _ := respEntry["routes"].([]any)
	okRoute, _ := okRoutes[0].(map[string]any)
	okHandlers, _ := okRoute["handle"].([]any)
	hdrHandler, _ := okHandlers[0].(map[string]any)
	reqCfg, _ := hdrHandler["request"].(map[string]any)
	setHdrs, _ := reqCfg["set"].(map[string]any)
	memberIDVals, _ := setHdrs["X-Ollin-Member-Id"].([]any)
	if len(memberIDVals) != 1 || memberIDVals[0] != "{http.reverse_proxy.header.X-Ollin-Member-Id}" {
		t.Fatalf("X-Ollin-Member-Id copy header = %v, want canonical {http.reverse_proxy.header.X-Ollin-Member-Id}", memberIDVals)
	}

	if err := client.RemoveAppRoute(context.Background(), "ollin_app_demo"); err != nil {
		t.Fatalf("RemoveAppRoute: %v", err)
	}
	if exists {
		t.Fatal("expected route to be removed")
	}
}

func TestHTTPCaddyClientInjectLauncherUpstream(t *testing.T) {
	var lastRoute map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&lastRoute); err != nil {
			t.Fatalf("decode caddy payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := apps.NewHTTPCaddyClientWithHTTP(server.Client(), server.URL, "127.0.0.1:8080")

	getSecondUpstreamDial := func() string {
		handleList, _ := lastRoute["handle"].([]any)
		if len(handleList) < 2 {
			t.Fatalf("expected 2 handlers in Caddy route, got %d", len(handleList))
		}
		proxy, _ := handleList[1].(map[string]any)
		upstreams, _ := proxy["upstreams"].([]any)
		first, _ := upstreams[0].(map[string]any)
		dial, _ := first["dial"].(string)
		return dial
	}

	// Disabled: routes directly to App container upstream.
	if err := client.UpsertAppRoute(context.Background(), apps.CaddyRoute{
		ID:             "ollin_app_notes",
		Host:           "notes.example.com",
		Upstream:       "127.0.0.1:8081",
		InjectLauncher: false,
	}); err != nil {
		t.Fatalf("UpsertAppRoute(false): %v", err)
	}
	if got := getSecondUpstreamDial(); got != "127.0.0.1:8081" {
		t.Fatalf("InjectLauncher=false dial = %q, want 127.0.0.1:8081", got)
	}

	// Enabled: routes through Ollin Core injection proxy upstream.
	if err := client.UpsertAppRoute(context.Background(), apps.CaddyRoute{
		ID:             "ollin_app_whoami",
		Host:           "whoami.example.com",
		Upstream:       "127.0.0.1:8082",
		InjectLauncher: true,
	}); err != nil {
		t.Fatalf("UpsertAppRoute(true): %v", err)
	}
	if got := getSecondUpstreamDial(); got != "127.0.0.1:8080" {
		t.Fatalf("InjectLauncher=true dial = %q, want 127.0.0.1:8080", got)
	}
}

func TestResolveHealthcheckURL(t *testing.T) {
	app := apps.App{
		Subdomain:     "nextcloud",
		HostPort:      8083,
		ContainerPort: 80,
		Healthcheck:   "status.php",
	}

	if got := apps.ResolveHealthcheckURL("", app); got != "http://127.0.0.1:8083/status.php" {
		t.Fatalf("host mode URL = %q, want http://127.0.0.1:8083/status.php", got)
	}
	if got := apps.ResolveHealthcheckURL("ollin_net", app); got != "http://ollin-app-nextcloud:80/status.php" {
		t.Fatalf("docker network URL = %q, want http://ollin-app-nextcloud:80/status.php", got)
	}
}

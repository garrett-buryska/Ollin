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

	if err := client.RemoveAppRoute(context.Background(), "ollin_app_demo"); err != nil {
		t.Fatalf("RemoveAppRoute: %v", err)
	}
	if exists {
		t.Fatal("expected route to be removed")
	}
}

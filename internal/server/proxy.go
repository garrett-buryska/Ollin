package server

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
)

const maxInjectedHTMLBytes = 10 << 20 // 10 MiB

func launcherInjectionProxy(cfg config.Config, appsMgr *apps.Manager, next http.Handler) http.Handler {
	coreOrigin := strings.TrimRight(cfg.OllinOrigin(), "/")
	escapedOrigin := html.EscapeString(coreOrigin)
	snippet := []byte(fmt.Sprintf(
		`<script src="%s/launcher.js" defer></script><ollin-app-launcher floating core-url="%s"></ollin-app-launcher>`,
		escapedOrigin,
		escapedOrigin,
	))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetURL, ok := appsMgr.ProxyTargetForHost(r.Context(), r.Host)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}

		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		proxy.ModifyResponse = func(resp *http.Response) error {
			return injectLauncherIntoHTMLResponse(resp, snippet)
		}
		proxy.ServeHTTP(w, r)
	})
}

func injectLauncherIntoHTMLResponse(resp *http.Response, snippet []byte) error {
	ct := resp.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "text/html") {
		return nil
	}

	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" && encoding != "gzip" {
		return nil
	}

	var reader io.Reader = resp.Body
	var gzReader *gzip.Reader
	if encoding == "gzip" {
		gzReader, err = gzip.NewReader(resp.Body)
		if err != nil {
			return nil
		}
		defer func() { _ = gzReader.Close() }()
		reader = gzReader
	}

	body, err := io.ReadAll(io.LimitReader(reader, maxInjectedHTMLBytes+1))
	if err != nil {
		return err
	}
	_ = resp.Body.Close()

	if len(body) > maxInjectedHTMLBytes {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if encoding == "gzip" {
			resp.Header.Del("Content-Encoding")
			resp.ContentLength = int64(len(body))
			resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
		return nil
	}

	out := body
	if idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>")); idx >= 0 {
		out = make([]byte, 0, len(body)+len(snippet))
		out = append(out, body[:idx]...)
		out = append(out, snippet...)
		out = append(out, body[idx:]...)
	}

	if encoding == "gzip" {
		resp.Header.Del("Content-Encoding")
	}
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	resp.Body = io.NopCloser(bytes.NewReader(out))
	return nil
}

# Go backend with embedded TypeScript frontend

Ollin uses a Go HTTP backend that serves a compiled React + TypeScript + Vite + Tailwind CSS frontend embedded directly into the binary via `go:embed`.

## Considered Options

- **Full-stack TypeScript (Node.js / Bun)**: Single language across stack, but requires shipping a JS runtime and `node_modules` or a separate static asset server on the Ubuntu host.
- **Go templates / HTMX**: Simpler build pipeline, but makes rich interactive UIs (such as a WYSIWYG/Markdown note editor and Month/Week/Day calendar views) harder to build cleanly.

## Consequences

- Deployment is a single self-contained binary with zero external CDNs or runtime Node.js dependency.
- Local development runs Vite's dev server proxied to Go, while production builds compile the frontend into `dist/` and embed it into the Go executable.

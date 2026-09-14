// Package console exposes the Admin Console SPA as an embedded
// filesystem for the AEGIS Gateway. F5b design D3: the Vite `dist/`
// output is baked into the binary; the gateway serves it at `/admin*`
// behind the authz.RequireAdminFlag middleware.
//
// The build step `pnpm --dir admin-console build:embed` populates dist/;
// for development builds without the SPA, a placeholder dist/.gitkeep
// keeps the embed non-empty.
package console

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
)

//go:embed all:dist
var distFS embed.FS

// DistFS returns a sub-filesystem rooted at dist/ so callers can mount
// specific files (index.html for SPA fallbacks) without seeing the
// wrapper directory in the URL.
func DistFS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("console: failed to sub distFS: " + err.Error())
	}
	return sub
}

// DistFSRoot returns the raw embed.FS for static mounting.
func DistFSRoot() embed.FS { return distFS }

// Mount attaches the Admin Console SPA to the Fiber app at the given
// prefix. The root path serves index.html; deeper paths serve dist
// files; unknown paths fall back to index.html so client-side
// routing works on refresh.
//
// The authz.RequireAdminFlag middleware is installed on the group
// before mounting; this function does NOT install it itself, so the
// caller can decide whether admin paths require the bearer (typical)
// or are mounted as public (rare).
func Mount(app *fiber.App, prefix string) {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("console: failed to sub distFS: " + err.Error())
	}
	staticHandler := http.FileServer(http.FS(sub))
	app.Use(prefix+"*", func(c fiber.Ctx) error {
		// Strip prefix and rewrite /admin → /index.html for SPA routes.
		p := strings.TrimPrefix(c.Path(), strings.TrimSuffix(prefix, "/"))
		if p == "" || p == "/" {
			p = "/index.html"
		}
		// Try the file directly first.
		f, err := sub.Open(strings.TrimPrefix(p, "/"))
		if err != nil {
			// Fall back to index.html for client-side routes.
			f, err = sub.Open("index.html")
			if err != nil {
				return c.Status(fiber.StatusNotFound).SendString("not found")
			}
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
		}
		if stat.IsDir() {
			f2, err := sub.Open("index.html")
			if err != nil {
				return c.Status(fiber.StatusNotFound).SendString("not found")
			}
			defer f2.Close()
			stat2, _ := f2.Stat()
			c.Set("Content-Type", "text/html")
			return c.Status(fiber.StatusOK).SendStream(f2, int(stat2.Size()))
		}
		// Detect content-type by the FILE's name (not the request path p:
		// SPA routes have a query string and no real extension, so checking
		// the request path would mislabel index.html as text/plain and break
		// strict clients like JSDOM). The fs.File Stat gives the actual basename.
		fileName := stat.Name()
		switch {
		case strings.HasSuffix(fileName, ".html"):
			c.Set("Content-Type", "text/html; charset=utf-8")
		case strings.HasSuffix(fileName, ".js") || strings.HasSuffix(fileName, ".mjs"):
			c.Set("Content-Type", "application/javascript")
		case strings.HasSuffix(fileName, ".css"):
			c.Set("Content-Type", "text/css")
		case strings.HasSuffix(fileName, ".svg"):
			c.Set("Content-Type", "image/svg+xml")
		case strings.HasSuffix(fileName, ".json"):
			c.Set("Content-Type", "application/json")
		}
		return c.Status(fiber.StatusOK).SendStream(f, int(stat.Size()))
	})
	_ = staticHandler // reserved for future streaming optimizations
}

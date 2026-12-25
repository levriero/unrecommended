package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed static
var staticFS embed.FS

var staticVersions = hashStatic()

var staticFiles = http.FileServerFS(staticFS)

func hashStatic() map[string]string {
	versions := make(map[string]string)

	err := fs.WalkDir(staticFS, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		b, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}

		sum := sha256.Sum256(b)
		versions[strings.TrimPrefix(path, "static/")] = hex.EncodeToString(sum[:8])

		return nil
	})
	if err != nil {
		panic(err)
	}

	return versions
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	v, ok := staticVersions[strings.TrimPrefix(r.URL.Path, "/static/")]
	if !ok {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("ETag", `"`+v+`"`)

	if r.URL.Query().Get("v") == v {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}

	staticFiles.ServeHTTP(w, r)
}

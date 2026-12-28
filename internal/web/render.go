package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/levriero/unrecommended/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"ago":      func(t time.Time) string { return ago(t, time.Now()) },
	"duration": duration,
	"static": func(name string) (string, error) {
		v, ok := staticVersions[name]
		if !ok {
			return "", fmt.Errorf("no static file %q", name)
		}

		return "/static/" + name + "?v=" + v, nil
	},
}).ParseFS(templateFS, "templates/*.html"))

type view struct {
	Title, Path string
	Unseen      store.UnseenCounts
	Notice      *notice
	Content     any
}

type notice struct {
	store.Channel

	Change string
}

func (s *Server) notice(r *http.Request) (*notice, error) {
	q := r.URL.Query()
	change := q.Get("change")

	var find func(context.Context, string) (store.Channel, error)

	switch change {
	case "added", "moved", "restored":
		find = s.Store.Channel
	case "removed":
		find = s.Store.RemovedChannel
	default:
		return nil, nil
	}

	c, err := find(r.Context(), q.Get("channel"))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return &notice{c, change}, nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, v view) {
	var err error

	v.Unseen, err = s.Store.UnseenCounts(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	v.Notice, err = s.notice(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.execute(w, r, status, name, v)
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request, status int, name string, v view) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name, v); err != nil {
		s.serverError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(b.Bytes())
}

func duration(d time.Duration) string {
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}

	return fmt.Sprintf("%d:%02d", m, s)
}

func ago(t, now time.Time) string {
	const day = 24 * time.Hour

	d := now.Sub(t)

	var (
		n    int
		unit string
	)

	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		n, unit = int(d/time.Minute), "minute"
	case d < day:
		n, unit = int(d/time.Hour), "hour"
	case d < 14*day:
		n, unit = int(d/day), "day"
	case d < 60*day:
		n, unit = int(d/(7*day)), "week"
	case d < 12*30*day:
		n, unit = int(d/(30*day)), "month"
	default:
		n, unit = max(int(d/(365*day)), 1), "year"
	}

	if n != 1 {
		unit += "s"
	}

	return fmt.Sprintf("%d %s ago", n, unit)
}

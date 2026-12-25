// Package web serves the app's pages: a list of unseen videos for each tier, a
// Watch page for each video that also lists its channel's latest videos, a
// History page of the videos marked seen, a Channels page for adding, moving
// and removing channels, and a page for each channel that shows its stored
// videos and can move or remove it. Moving or removing a channel shows a
// message that can undo it.
//
// Every page works without JavaScript, but opening a Watch page marks its video
// seen only with JavaScript on.
package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/levriero/unrecommended/internal/details"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var staticVersions = hashStatic()

var staticFiles = http.FileServerFS(staticFS)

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

const (
	pageSize    = 24
	latestSize  = 7
	unseenOnAdd = 3
)

// A Server handles the app's HTTP requests. Store, Feeds and YouTube must
// be set before Handler is called.
type Server struct {
	Store   *store.Store
	Feeds   *feed.Client
	YouTube *youtube.Client

	// Logger records errors that a request can't recover from, and failures to
	// get an added channel's picture or video lengths. If it is nil, the server
	// uses slog.Default().
	Logger *slog.Logger

	// AllowedHosts lists host names, without ports, that the server answers
	// to as well as IP addresses, "localhost" and names ending in
	// ".localhost". The server replies 400 Bad Request to any other host.
	AllowedHosts []string

	// Dev makes all of a newly added channel's videos unseen, instead of
	// only its 3 most recent.
	Dev bool
}

// Handler returns the server's routes. It rejects requests for hosts it
// doesn't answer to, as AllowedHosts describes, and state-changing requests
// that a browser marks as cross-origin.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.unseen(store.Subscribed, "Subscribed"))
	mux.HandleFunc("GET /followed", s.unseen(store.Followed, "Followed"))
	mux.HandleFunc("GET /history", s.history)
	mux.HandleFunc("GET /watch/{id}", s.watch)
	mux.HandleFunc("POST /videos/{id}/seen", s.markSeen)
	mux.HandleFunc("POST /videos/{id}/unseen", s.markUnseen)
	mux.HandleFunc("GET /channels", s.channels)
	mux.HandleFunc("POST /channels", s.addChannel)
	mux.HandleFunc("GET /channels/{id}", s.channel)
	mux.HandleFunc("POST /channels/{id}/tier", s.setTier)
	mux.HandleFunc("POST /channels/{id}/remove", s.removeChannel)
	mux.HandleFunc("POST /channels/{id}/restore", s.restoreChannel)
	mux.HandleFunc("GET /static/", serveStatic)

	return s.checkHost(http.NewCrossOriginProtection().Handler(mux))
}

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

func (s *Server) checkHost(next http.Handler) http.Handler {
	allowed := make(map[string]bool, len(s.AllowedHosts))
	for _, h := range s.AllowedHosts {
		allowed[strings.ToLower(h)] = true
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}

		host = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
		if !allowed[host] && !safeHost(host) {
			http.Error(w, "Unknown host. Add it to UNRECOMMENDED_ALLOWED_HOSTS to use the app through it.", http.StatusBadRequest)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func safeHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}

	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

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

type videoList struct {
	store.Page

	After string
}

func (s *Server) unseen(tier store.Tier, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		after := r.FormValue("after")

		p, err := s.Store.Unseen(r.Context(), tier, after, pageSize)
		if err != nil {
			s.storeError(w, r, err)
			return
		}

		s.render(w, r, http.StatusOK, "unseen.html", view{Title: title, Path: r.URL.Path, Content: videoList{p, after}})
	}
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	after := r.FormValue("after")

	p, err := s.Store.History(r.Context(), after, pageSize)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "history.html", view{Title: "History", Path: "/history", Content: videoList{p, after}})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Video(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	p, err := s.Store.ChannelVideos(r.Context(), v.ChannelID, "", latestSize+1)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	latest := slices.DeleteFunc(p.Videos, func(l store.Video) bool { return l.ID == v.ID })

	s.render(w, r, http.StatusOK, "watch.html", view{Title: v.Title, Content: struct {
		store.Video

		Latest []store.Video
	}{v, latest[:min(len(latest), latestSize)]}})
}

func (s *Server) markSeen(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkSeen, cmp.Or(r.Referer(), "/"))
}

func (s *Server) markUnseen(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkUnseen, cmp.Or(r.Referer(), "/"))
}

func (s *Server) update(w http.ResponseWriter, r *http.Request, fn func(context.Context, string) error, location string) {
	if err := fn(r.Context(), r.PathValue("id")); err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, location, http.StatusSeeOther) //nolint:gosec // callers pass fixed paths or the Referer of a request that Handler checked is same-origin
}

func (s *Server) channel(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	after := r.FormValue("after")

	p, err := s.Store.ChannelVideos(r.Context(), c.ID, after, pageSize)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "channel.html", view{Title: c.Name, Path: "/channels", Content: struct {
		videoList

		Channel store.Channel
	}{videoList{p, after}, c}})
}

type channelsPage struct {
	Subscribed, Followed []store.Channel
	Checked              time.Time
	Failing              int

	Error string
	URL   string
	Tier  store.Tier
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	s.renderChannels(w, r, http.StatusOK, channelsPage{Tier: store.Subscribed})
}

func (s *Server) addChannel(w http.ResponseWriter, r *http.Request) {
	page := channelsPage{
		URL:  strings.TrimSpace(r.FormValue("url")),
		Tier: store.Tier(r.FormValue("tier")),
	}

	fail := func(status int, msg string) {
		page.Error = msg
		s.renderChannels(w, r, status, page)
	}
	if !page.Tier.Valid() {
		fail(http.StatusBadRequest, "Choose Subscribed or Followed.")
		return
	}

	id, err := s.YouTube.ChannelID(r.Context(), page.URL)
	if errors.Is(err, youtube.ErrNotChannel) {
		fail(http.StatusBadRequest, "That isn't a YouTube channel. Paste the channel's URL, such as https://www.youtube.com/@name.")
		return
	}

	if err != nil {
		fail(http.StatusBadGateway, fmt.Sprintf("Couldn't look up the channel: %v", err))
		return
	}

	duplicate := func(c store.Channel) {
		fail(http.StatusConflict, fmt.Sprintf("This channel is already added as %q.", c.Name))
	}
	c, err := s.Store.Channel(r.Context(), id)
	if err == nil {
		duplicate(c)
		return
	}

	if !errors.Is(err, store.ErrNotFound) {
		s.serverError(w, r, err)
		return
	}

	f, err := s.Feeds.Fetch(r.Context(), id)
	if err != nil {
		fail(http.StatusBadGateway, fmt.Sprintf("Couldn't read the channel's feed: %v", err))
		return
	}

	unseen := unseenOnAdd
	if s.Dev {
		unseen = len(f.Videos)
	}

	c, err = s.Store.AddChannel(r.Context(), f, page.Tier, unseen)
	if dup, ok := errors.AsType[*store.DuplicateChannelError](err); ok {
		duplicate(dup.Channel)
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	if err := details.Update(r.Context(), s.Store, s.YouTube, c); err != nil {
		s.logger().Warn("adding channel: updating details", "channel", c.ID, "name", c.Name, "err", err)
	}

	http.Redirect(w, r, changeURL("/channels", "added", c.ID), http.StatusSeeOther)
}

func (s *Server) setTier(w http.ResponseWriter, r *http.Request) {
	tier := store.Tier(r.FormValue("tier"))
	if !tier.Valid() {
		http.Error(w, "Choose Subscribed or Followed.", http.StatusBadRequest)
		return
	}

	s.update(w, r, func(ctx context.Context, id string) error {
		return s.Store.SetTier(ctx, id, tier)
	}, changeURL(cmp.Or(r.Referer(), "/channels"), "moved", r.PathValue("id")))
}

func (s *Server) removeChannel(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.RemoveChannel, changeURL("/channels", "removed", r.PathValue("id")))
}

func (s *Server) restoreChannel(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.RestoreChannel, changeURL("/channels", "restored", r.PathValue("id")))
}

func changeURL(page, change, channelID string) string {
	u, err := url.Parse(page)
	if err != nil {
		return "/channels"
	}

	q := u.Query()
	q.Set("change", change)
	q.Set("channel", channelID)
	u.RawQuery = q.Encode()

	return u.String()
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

func (s *Server) renderChannels(w http.ResponseWriter, r *http.Request, status int, page channelsPage) {
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	for _, c := range channels {
		if c.Tier == store.Subscribed {
			page.Subscribed = append(page.Subscribed, c)
		} else {
			page.Followed = append(page.Followed, c)
		}

		if c.LastError != "" {
			page.Failing++
		} else if page.Checked.IsZero() || c.LastSuccess.Before(page.Checked) {
			page.Checked = c.LastSuccess
		}
	}

	s.render(w, r, status, "channels.html", view{Title: "Channels", Path: "/channels", Content: page})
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

	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name, v); err != nil {
		s.serverError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(b.Bytes())
}

func (s *Server) logger() *slog.Logger {
	return cmp.Or(s.Logger, slog.Default())
}

func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}

	s.serverError(w, r, err)
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.logger().Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, "Internal server error", http.StatusInternalServerError)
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

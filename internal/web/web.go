// Package web serves the app's pages: the home page grid of new videos, a
// Watch page for each video, a Recently seen page of the videos marked seen, a
// Channels page for adding, moving and removing channels, and a page for each
// channel that shows its stored videos.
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
	"page": func(title, path string) any {
		return struct{ Title, Path string }{title, path}
	},
	"static": func(name string) (string, error) {
		v, ok := staticVersions[name]
		if !ok {
			return "", fmt.Errorf("no static file %q", name)
		}

		return "/static/" + name + "?v=" + v, nil
	},
}).ParseFS(templateFS, "templates/*.html"))

const unseenOnAdd = 3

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
	// only its 3 most recent. A followed channel's videos older than
	// store.FollowWindow are still stored as seen.
	Dev bool
}

// Handler returns the server's routes. It rejects requests for hosts it
// doesn't answer to, as AllowedHosts describes, and state-changing requests
// that a browser marks as cross-origin.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /watch/{id}", s.watch)
	mux.HandleFunc("POST /videos/{id}/seen", s.setSeen(s.Store.MarkSeen))
	mux.HandleFunc("POST /videos/{id}/unseen", s.setSeen(s.Store.MarkUnseen))
	mux.HandleFunc("GET /seen", s.seen)
	mux.HandleFunc("GET /channels", s.channels)
	mux.HandleFunc("POST /channels", s.addChannel)
	mux.HandleFunc("GET /channels/{id}", s.channel)
	mux.HandleFunc("POST /channels/{id}/tier", s.setTier)
	mux.HandleFunc("POST /channels/{id}/remove", s.removeChannel)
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

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	subs, err := s.Store.Subscriptions(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	following, err := s.Store.Following(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "home.html", map[string]any{
		"Subscriptions": homeCards(subs),
		"Following":     homeCards(following),
	})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Video(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "watch.html", v)
}

func (s *Server) setSeen(set func(context.Context, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := set(r.Context(), r.PathValue("id")); err != nil {
			s.storeError(w, r, err)
			return
		}

		if r.Header.Get("Accept") != "application/json" {
			http.Redirect(w, r, returnPath(r), http.StatusSeeOther) //nolint:gosec // returnPath returns a path on this site
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

func returnPath(r *http.Request) string {
	u, err := url.Parse(r.FormValue("return"))
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}

	return u.String()
}

func (s *Server) seen(w http.ResponseWriter, r *http.Request) {
	videos, err := s.Store.RecentlySeen(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	cards := make([]card, 0, len(videos))
	for _, v := range videos {
		cards = append(cards, card{Video: v, Return: "/seen"})
	}

	s.render(w, r, http.StatusOK, "seen.html", cards)
}

type card struct {
	store.Video

	Return string
}

func homeCards(videos []store.Video) []card {
	cards := make([]card, 0, len(videos))

	for i, v := range videos {
		next := v
		if i+1 < len(videos) {
			next = videos[i+1]
		} else if i > 0 {
			next = videos[i-1]
		}

		cards = append(cards, card{Video: v, Return: "/#video-" + next.ID})
	}

	return cards
}

func channelPath(id string) string {
	return "/channels/" + url.PathEscape(id)
}

func (s *Server) channel(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	videos, err := s.Store.ChannelVideos(r.Context(), c.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	cards := make([]card, 0, len(videos))
	for _, v := range videos {
		cards = append(cards, card{Video: v, Return: channelPath(c.ID) + "#video-" + v.ID})
	}

	s.render(w, r, http.StatusOK, "channel.html", struct {
		Channel store.Channel
		Videos  []card
	}{c, cards})
}

type channelsPage struct {
	Channels []store.Channel
	Added    *store.Channel
	Error    string
	URL      string
	Tier     store.Tier
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	s.renderChannels(w, r, http.StatusOK, channelsPage{Tier: store.Subscribed}, r.FormValue("added"))
}

func (s *Server) addChannel(w http.ResponseWriter, r *http.Request) {
	page := channelsPage{
		URL:  strings.TrimSpace(r.FormValue("url")),
		Tier: store.Tier(r.FormValue("tier")),
	}

	fail := func(status int, msg string) {
		page.Error = msg
		s.renderChannels(w, r, status, page, "")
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

	http.Redirect(w, r, "/channels?added="+url.QueryEscape(c.ID), http.StatusSeeOther)
}

func (s *Server) setTier(w http.ResponseWriter, r *http.Request) {
	tier := store.Tier(r.FormValue("tier"))
	if !tier.Valid() {
		http.Error(w, "Choose Subscribed or Followed.", http.StatusBadRequest)
		return
	}

	if err := s.Store.SetTier(r.Context(), r.PathValue("id"), tier); err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, "/channels", http.StatusSeeOther)
}

func (s *Server) removeChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.RemoveChannel(r.Context(), r.PathValue("id")); err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, "/channels", http.StatusSeeOther)
}

func (s *Server) renderChannels(w http.ResponseWriter, r *http.Request, status int, page channelsPage, added string) {
	var err error

	page.Channels, err = s.Store.Channels(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	if i := slices.IndexFunc(page.Channels, func(c store.Channel) bool { return c.ID == added }); i >= 0 {
		page.Added = &page.Channels[i]
	}

	s.render(w, r, status, "channels.html", page)
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name, data); err != nil {
		s.serverError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
	}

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
	case d < 24*time.Hour:
		n, unit = int(d/time.Hour), "hour"
	case d < 30*24*time.Hour:
		n, unit = int(d/(24*time.Hour)), "day"
	case d < 12*30*24*time.Hour:
		n, unit = int(d/(30*24*time.Hour)), "month"
	default:
		n, unit = max(int(d/(365*24*time.Hour)), 1), "year"
	}

	if n != 1 {
		unit += "s"
	}

	return fmt.Sprintf("%d %s ago", n, unit)
}

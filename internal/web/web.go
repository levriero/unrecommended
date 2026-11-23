// Package web serves the app's pages: the home page grid of new videos, a
// Watch page for each video, a Recently seen page for undoing opens and
// dismissals, a Channels page for adding, moving and removing channels, and a
// page for each channel that shows its stored videos.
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

	"github.com/levriero/unrecommended/internal/channelurl"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// staticVersions maps the name of each file in static, such as "style.css",
// to a hash of its contents.
var staticVersions = hashStatic()

var staticFiles = http.FileServerFS(staticFS)

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"ago": func(t time.Time) string { return ago(t, time.Now()) },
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
	"cards": func(videos []store.Video, action string) []card {
		cards := make([]card, 0, len(videos))
		for _, v := range videos {
			cards = append(cards, card{Video: v, Action: action})
		}

		return cards
	},
}).ParseFS(templateFS, "templates/*.html"))

// unseenOnAdd is how many of a newly added channel's most recent videos stay
// unseen, so the channel shows on the home page straight away.
const unseenOnAdd = 3

// A Server handles the app's HTTP requests. Store, Feeds and Resolver must
// be set before Handler is called.
type Server struct {
	Store    *store.Store
	Feeds    *feed.Client
	Resolver *channelurl.Resolver

	// Logger records errors that a request can't recover from. If it is nil,
	// the server uses slog.Default().
	Logger *slog.Logger

	// AllowedHosts lists host names, without ports, that the server answers
	// to as well as IP addresses, "localhost" and names ending in
	// ".localhost". The server replies 400 Bad Request to a request for any
	// other host, which stops a web page that has rebound its own domain name
	// to the server's address from using the app.
	AllowedHosts []string

	// Dev makes all of a newly added channel's videos unseen, instead of
	// only its 3 most recent, so the home page fills when trying the app out.
	// A followed channel's videos older than store.FollowWindow are still
	// stored as seen.
	Dev bool
}

// Handler returns the server's routes. It rejects requests for hosts it
// doesn't answer to, as AllowedHosts describes, and state-changing requests
// that a browser marks as cross-origin.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /watch/{id}", s.watch)
	mux.HandleFunc("POST /videos/{id}/open", s.open)
	mux.HandleFunc("POST /videos/{id}/dismiss", s.dismiss)
	mux.HandleFunc("POST /videos/{id}/unseen", s.unseen)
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

// serveStatic serves a file from static. A request whose v parameter matches
// the file's hash, as in the URLs the static template function writes, can be
// cached for a year, because a new build that changes the file changes the
// URL. Any other request must be revalidated.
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

// safeHost reports whether host is an IP address or a localhost name. DNS
// rebinding needs a domain name that an attacker controls, so a request for
// one of these can't come from a rebound page.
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
		"Subscriptions": subs,
		"Following":     following,
	})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Video(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "watch.html", v)
}

func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkSeen, "/watch/"+url.PathEscape(r.PathValue("id")), "")
}

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) {
	if !s.mutate(w, r, s.Store.Dismiss, "Only unseen videos from subscribed channels can be dismissed.") {
		return
	}

	switch r.Header.Get("X-Unrecommended-Response") {
	case "empty":
		w.WriteHeader(http.StatusNoContent)
	case "card":
		v, err := s.Store.Video(r.Context(), r.PathValue("id"))
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}

		if err != nil {
			s.serverError(w, r, err)
			return
		}

		c := card{Video: v, Back: channelPath(v.ChannelID), Seen: !v.SeenAt.IsZero()}
		if c.Seen && !v.SeenByStore {
			c.Action = "unseen"
		}

		s.render(w, r, http.StatusOK, "card", c)
	default:
		http.Redirect(w, r, back(r, "/"), http.StatusSeeOther)
	}
}

func (s *Server) unseen(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkUnseen, back(r, "/seen"),
		"Only videos you opened or dismissed can be marked unseen.")
}

// back returns the path in the request's back form value, which a grid with a
// Back path adds to its cards' actions, or def if the value is missing or
// isn't a path on this server.
func back(r *http.Request, def string) string {
	p := r.FormValue("back")
	// A browser reads a backslash as a slash and drops tabs and newlines, so
	// "//host", "/\host" and "/\t/host" are all URLs on another host.
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") ||
		strings.ContainsFunc(p, func(c rune) bool { return c == '\\' || c < ' ' || c == 0x7f }) {
		return def
	}

	return p
}

// update runs a mutation and redirects to location on success.
func (s *Server) update(w http.ResponseWriter, r *http.Request, fn func(context.Context, string) error, location, refused string) {
	if s.mutate(w, r, fn, refused) {
		http.Redirect(w, r, location, http.StatusSeeOther)
	}
}

// mutate calls fn with the ID in the request's path and reports success. On
// failure it writes an error response, using refused for store.ErrNotAllowed.
func (s *Server) mutate(w http.ResponseWriter, r *http.Request, fn func(context.Context, string) error, refused string) bool {
	err := fn(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrNotAllowed):
		http.Error(w, refused, http.StatusConflict)
	case err != nil:
		s.serverError(w, r, err)
	default:
		return true
	}

	return false
}

func (s *Server) seen(w http.ResponseWriter, r *http.Request) {
	videos, err := s.Store.RecentlySeen(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "seen.html", videos)
}

// A card is a video in a grid. Action is "dismiss", "unseen" or empty.
// Seen marks the thumbnail as seen in a grid that mixes seen and unseen videos.
// Back is the channel page to return to, or empty to use the action's default.
type card struct {
	store.Video

	Action string
	Seen   bool
	Back   string
}

func channelPath(id string) string {
	return "/channels/" + url.PathEscape(id)
}

func (s *Server) channel(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	videos, err := s.Store.ChannelVideos(r.Context(), c.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	var cards []card

	for _, v := range videos {
		seen := !v.SeenAt.IsZero()

		var action string

		switch {
		case !seen && c.Tier == store.Subscribed:
			action = "dismiss"
		case seen && !v.SeenByStore:
			action = "unseen"
		}

		cards = append(cards, card{Video: v, Action: action, Seen: seen, Back: channelPath(c.ID)})
	}

	s.render(w, r, http.StatusOK, "channel.html", struct {
		Channel store.Channel
		Videos  []card
	}{c, cards})
}

type channelsPage struct {
	Channels []store.Channel
	// Added is the channel in Channels that was just added, or nil.
	Added *store.Channel
	Error string
	URL   string
	Tier  store.Tier
}

// channels serves the Channels page. The added query parameter, which
// addChannel redirects with, names a channel to point out as just added.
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

	id, err := s.Resolver.Resolve(r.Context(), page.URL)
	if errors.Is(err, channelurl.ErrNotChannel) {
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
	// Checking first avoids a fetch, which may retry, for a channel that is
	// already added. AddChannel checks again in case another request adds the
	// channel during the fetch.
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

	http.Redirect(w, r, "/channels?added="+url.QueryEscape(c.ID), http.StatusSeeOther)
}

func (s *Server) setTier(w http.ResponseWriter, r *http.Request) {
	tier := store.Tier(r.FormValue("tier"))
	if !tier.Valid() {
		http.Error(w, "Choose Subscribed or Followed.", http.StatusBadRequest)
		return
	}

	s.update(w, r, func(ctx context.Context, id string) error {
		return s.Store.SetTier(ctx, id, tier)
	}, "/channels", "")
}

func (s *Server) removeChannel(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.RemoveChannel, "/channels", "")
}

// renderChannels renders the Channels page with the store's channels. If one
// has the ID added, the page points it out as just added.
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
	w.WriteHeader(status)
	w.Write(b.Bytes())
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	cmp.Or(s.Logger, slog.Default()).Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, "Internal server error", http.StatusInternalServerError)
}

// ago describes how long before now t was, in the largest whole unit.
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
		// Twelve 30-day months are 5 days short of a year, so d can be under
		// 365 days here.
		n, unit = max(int(d/(365*24*time.Hour)), 1), "year"
	}

	if n != 1 {
		unit += "s"
	}

	return fmt.Sprintf("%d %s ago", n, unit)
}

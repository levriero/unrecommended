// Package web serves the app's pages: a list of unseen videos for each tier, a
// Watch page for each video, a History page of the videos marked seen, a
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
	"encoding/json"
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
	"strconv"
	"strings"
	"time"

	"github.com/levriero/unrecommended/internal/channelurl"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
)

//go:embed templates
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var staticVersions = hashStatic()

var staticFiles = http.FileServerFS(staticFS)

const (
	pageSize    = 24
	sidebarSize = 7

	unseenOnAdd = 3
)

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
	mux.HandleFunc("GET /{$}", s.unseen(store.Subscribed))
	mux.HandleFunc("GET /followed", s.unseen(store.Followed))
	mux.HandleFunc("GET /history", s.history)
	mux.HandleFunc("GET /watch/{id}", s.watch)
	mux.HandleFunc("POST /videos/{id}/seen", s.setSeen(s.Store.MarkSeen))
	mux.HandleFunc("POST /videos/{id}/unseen", s.setSeen(s.Store.MarkUnseen))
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

func (s *Server) unseen(tier store.Tier) http.HandlerFunc {
	path := tierPath(tier)

	return func(w http.ResponseWriter, r *http.Request) {
		since := time.Now()
		if ms, err := strconv.ParseInt(r.FormValue("since"), 10, 64); err == nil && ms < since.UnixMilli() {
			since = time.UnixMilli(ms)
		}

		p, err := s.Store.Unseen(r.Context(), tier, since, pageNumber(r), pageSize)
		if err != nil {
			s.serverError(w, r, err)
			return
		}

		l := newList(p, path, url.Values{"since": {strconv.FormatInt(since.UnixMilli(), 10)}})
		l.Empty = "No unseen videos."

		for i, v := range p.Videos {
			next := v
			if i+1 < len(p.Videos) {
				next = p.Videos[i+1]
			} else if i > 0 {
				next = p.Videos[i-1]
			}

			l.Cards = append(l.Cards, card{
				Video:       v,
				Return:      r.URL.RequestURI() + "#video-" + next.ID,
				ShowChannel: true,
			})
		}

		s.render(w, r, http.StatusOK, listTemplate, page{Title: tierName(tier), Section: path, Content: l})
	}
}

func historyPlace(r *http.Request) store.Place {
	at, before := r.FormValue("before"), true
	if at == "" {
		at, before = r.FormValue("after"), false
	}

	seenAt, id, _ := strings.Cut(at, ".")

	ms, err := strconv.ParseInt(seenAt, 10, 64)
	if err != nil {
		return store.Place{}
	}

	return store.Place{SeenAt: time.UnixMilli(ms), ID: id, Before: before}
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.History(r.Context(), pageNumber(r), pageSize, historyPlace(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	l := newHistoryList(p)
	l.Empty = "Videos you watch or mark as seen appear here."
	l.History = true

	for _, v := range p.Videos {
		l.Cards = append(l.Cards, card{Video: v, Return: r.URL.RequestURI(), ShowChannel: true, ShowSeenAt: true})
	}

	s.render(w, r, http.StatusOK, listTemplate, page{Title: "History", Section: "/history", Content: l})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Video(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	latest, err := s.Store.ChannelVideos(r.Context(), v.ChannelID, 1, sidebarSize+1)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	others := slices.DeleteFunc(latest.Videos, func(o store.Video) bool { return o.ID == v.ID })

	content := watchPage{Video: v}
	for _, o := range others[:min(len(others), sidebarSize)] {
		content.More = append(content.More, card{Video: o, Return: r.URL.Path + "#video-" + o.ID})
	}

	s.render(w, r, http.StatusOK, watchTemplate, page{Title: v.Title, Path: r.URL.Path, Content: content})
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

		counts, err := s.unseenCounts(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}

		w.Header().Set("Content-Type", "application/json")

		if err := json.NewEncoder(w).Encode(counts); err != nil {
			s.logger().Warn("writing unseen counts", "err", err)
		}
	}
}

func returnPath(r *http.Request) string {
	u, err := url.Parse(r.FormValue("return"))
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}

	return u.String()
}

func (s *Server) channel(w http.ResponseWriter, r *http.Request) {
	c, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	p, err := s.Store.ChannelVideos(r.Context(), c.ID, pageNumber(r), pageSize)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	n, err := s.notice(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	path := channelPath(c.ID)
	l := newList(p, path, nil)
	l.Empty = "This channel has no videos yet."

	if p.Number > 1 {
		path += "?p=" + strconv.Itoa(p.Number)
	}

	for _, v := range p.Videos {
		l.Cards = append(l.Cards, card{Video: v, Return: r.URL.RequestURI() + "#video-" + v.ID})
	}

	s.render(w, r, http.StatusOK, channelTemplate, page{
		Title:   c.Name,
		Section: "/channels",
		Path:    path,
		Notice:  n,
		Content: channelPage{Channel: c, List: l},
	})
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	s.renderChannels(w, r, http.StatusOK, addForm{Tier: store.Subscribed})
}

func (s *Server) addChannel(w http.ResponseWriter, r *http.Request) {
	form := addForm{
		URL:  strings.TrimSpace(r.FormValue("url")),
		Tier: store.Tier(r.FormValue("tier")),
	}

	fail := func(status int, msg string) {
		form.Error = msg
		s.renderChannels(w, r, status, form)
	}
	if !form.Tier.Valid() {
		fail(http.StatusBadRequest, "Choose Subscribed or Followed.")
		return
	}

	id, err := s.Resolver.Resolve(r.Context(), form.URL)
	if errors.Is(err, channelurl.ErrNotChannel) {
		fail(http.StatusBadRequest, "That isn't a YouTube channel. Paste the channel's address, such as https://www.youtube.com/@name.")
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

	c, err = s.Store.AddChannel(r.Context(), f, form.Tier, unseen)
	if dup, ok := errors.AsType[*store.DuplicateChannelError](err); ok {
		duplicate(dup.Channel)
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	if err := s.addDetails(r.Context(), c.ID); err != nil {
		s.logger().Warn("adding channel: details", "channel", c.ID, "name", c.Name, "err", err)
	}

	http.Redirect(w, r, "/channels?added="+url.QueryEscape(c.ID), http.StatusSeeOther)
}

func (s *Server) addDetails(ctx context.Context, id string) error {
	d, err := s.Feeds.FetchDetails(ctx, id)
	if err != nil {
		return err
	}

	return s.Store.RecordDetails(ctx, d)
}

func (s *Server) setTier(w http.ResponseWriter, r *http.Request) {
	tier := store.Tier(r.FormValue("tier"))
	if !tier.Valid() {
		http.Error(w, "Choose Subscribed or Followed.", http.StatusBadRequest)
		return
	}

	id := r.PathValue("id")
	if err := s.Store.SetTier(r.Context(), id, tier); err != nil {
		s.storeError(w, r, err)
		return
	}

	path, query := "/channels", url.Values{"moved": {id}}
	if from, err := url.Parse(r.FormValue("return")); err == nil && from.EscapedPath() == channelPath(id) {
		path = channelPath(id)

		if p := from.Query().Get("p"); p != "" {
			query.Set("p", p)
		}
	}

	http.Redirect(w, r, path+"?"+query.Encode(), http.StatusSeeOther) //nolint:gosec // path is /channels or an escaped path under it
}

func (s *Server) removeChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	err := s.Store.RemoveChannel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		_, err = s.Store.RemovedChannel(r.Context(), id)
	}

	if err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, "/channels?removed="+url.QueryEscape(id), http.StatusSeeOther)
}

func (s *Server) restoreChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	err := s.Store.RestoreChannel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		_, err = s.Store.Channel(r.Context(), id)
	}

	if err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, "/channels", http.StatusSeeOther)
}

func (s *Server) renderChannels(w http.ResponseWriter, r *http.Request, status int, form addForm) {
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	n, err := s.notice(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	var (
		subscribed, followed []store.Channel
		checked              time.Time
		failing              int
	)

	for _, c := range channels {
		if c.LastError != "" {
			failing++
		} else if checked.IsZero() || c.LastSuccess.Before(checked) {
			checked = c.LastSuccess
		}

		if c.Tier == store.Followed {
			followed = append(followed, c)
		} else {
			subscribed = append(subscribed, c)
		}
	}

	s.render(w, r, status, channelsTemplate, page{
		Title:   "Channels",
		Section: "/channels",
		Path:    "/channels",
		Notice:  n,
		Content: channelsPage{
			Form:     form,
			Sections: []section{{store.Subscribed, subscribed}, {store.Followed, followed}},
			Checked:  checked,
			Failing:  failing,
		},
	})
}

func (s *Server) notice(r *http.Request) (notice, error) {
	q := r.URL.Query()

	switch {
	case q.Has("removed"):
		c, err := s.Store.RemovedChannel(r.Context(), q.Get("removed"))
		if err != nil {
			return notice{}, ignoreNotFound(err)
		}

		return notice{Text: c.Name + " removed.", UndoAction: channelPath(c.ID) + "/restore"}, nil
	case q.Has("moved"):
		c, err := s.Store.Channel(r.Context(), q.Get("moved"))
		if err != nil {
			return notice{}, ignoreNotFound(err)
		}

		return notice{
			Text:       fmt.Sprintf("%s moved to %s.", c.Name, tierName(c.Tier)),
			UndoAction: channelPath(c.ID) + "/tier",
			UndoTier:   otherTier(c.Tier),
		}, nil
	case q.Has("added"):
		c, err := s.Store.Channel(r.Context(), q.Get("added"))
		if err != nil {
			return notice{}, ignoreNotFound(err)
		}

		return notice{Text: fmt.Sprintf("%s added to %s.", c.Name, tierName(c.Tier)), Link: channelPath(c.ID)}, nil
	default:
		return notice{}, nil
	}
}

func ignoreNotFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}

	return err
}

func otherTier(t store.Tier) store.Tier {
	if t == store.Subscribed {
		return store.Followed
	}

	return store.Subscribed
}

func (s *Server) unseenCounts(ctx context.Context) (unseenCounts, error) {
	subscribed, err := s.Store.UnseenCount(ctx, store.Subscribed)
	if err != nil {
		return unseenCounts{}, err
	}

	followed, err := s.Store.UnseenCount(ctx, store.Followed)
	if err != nil {
		return unseenCounts{}, err
	}

	return unseenCounts{Subscribed: subscribed, Followed: followed}, nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, t *template.Template, p page) {
	var err error

	p.Unseen, err = s.unseenCounts(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, "base", p); err != nil {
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

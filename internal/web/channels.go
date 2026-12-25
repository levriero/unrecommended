package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/store"
)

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

	c, err := s.Channels.Add(r.Context(), page.URL, page.Tier)
	if errors.Is(err, channels.ErrNotChannel) {
		fail(http.StatusBadRequest, "That isn't a YouTube channel. Paste the channel's URL, such as https://www.youtube.com/@name.")
		return
	}

	if dup, ok := errors.AsType[*store.DuplicateChannelError](err); ok {
		fail(http.StatusConflict, fmt.Sprintf("This channel is already added as %q.", dup.Channel.Name))
		return
	}

	if fetchErr, ok := errors.AsType[*channels.FetchError](err); ok {
		fail(http.StatusBadGateway, fmt.Sprintf("Couldn't read the channel from YouTube: %v", fetchErr))
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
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

func (s *Server) renderChannels(w http.ResponseWriter, r *http.Request, status int, page channelsPage) {
	all, err := s.Store.Channels(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	for _, c := range all {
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

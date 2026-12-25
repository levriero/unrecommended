package channels_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/store"
)

func TestAddErrors(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	_, m := setup(t, failing.URL)

	isFetchError := func(err error) bool {
		_, ok := errors.AsType[*channels.FetchError](err)
		return ok
	}

	for _, tt := range []struct {
		name, url string
		want      func(error) bool
	}{
		{"not a channel", "https://example.com/", func(err error) bool { return errors.Is(err, channels.ErrNotChannel) && !isFetchError(err) }},
		{"failed lookup", "@handle", isFetchError},
		{"failed feed", "https://www.youtube.com/channel/" + badChannel, isFetchError},
		{"added before", "https://www.youtube.com/channel/" + goodChannel, func(err error) bool {
			dup, ok := errors.AsType[*store.DuplicateChannelError](err)
			return ok && dup.Channel.ID == goodChannel
		}},
	} {
		if c, err := m.Add(t.Context(), tt.url, store.Subscribed); !tt.want(err) {
			t.Errorf("%s: Add() = %+v, %v (%T)", tt.name, c, err, err)
		}
	}

	if err := m.Store.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Add(t.Context(), "https://www.youtube.com/channel/"+badChannel, store.Subscribed); err == nil || isFetchError(err) {
		t.Errorf("Add() with a closed store error = %v, want an error that doesn't blame YouTube", err)
	}
}

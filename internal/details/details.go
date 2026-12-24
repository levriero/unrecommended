// Package details stores what a channel's feed leaves out: the channel's
// picture and the lengths of its videos.
package details

import (
	"context"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

// Update fetches and stores the picture of c and the lengths of the videos that
// Store.VideosWithoutLength lists for it, stopping at the first error. If c has
// a picture and every video has a length, Update sends no requests.
//
// Update returns an error wrapping store.ErrNotFound if the channel or a video
// was removed in the meantime.
func Update(ctx context.Context, s *store.Store, yt *youtube.Client, c store.Channel) error {
	videos, err := s.VideosWithoutLength(ctx, c.ID)
	if err != nil {
		return err
	}

	if c.Picture != "" && len(videos) == 0 {
		return nil
	}

	picture, err := yt.ChannelPicture(ctx, c.ID)
	if err != nil {
		return err
	}

	if err := s.SetPicture(ctx, c.ID, picture); err != nil {
		return err
	}

	for _, v := range videos {
		length, err := yt.VideoLength(ctx, v.ID)
		if err != nil {
			return err
		}

		if err := s.SetLength(ctx, v.ID, length); err != nil {
			return err
		}
	}

	return nil
}

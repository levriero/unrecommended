// Package details stores what a channel's feed leaves out: the channel's
// picture and the lengths of its videos.
package details

import (
	"context"
	"errors"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

// Update refreshes the channel picture and fills in missing video lengths for
// the latest feed. It skips YouTube requests if both are complete.
//
// Update skips videos that YouTube doesn't have and wraps
// [youtube.ErrNotFound] for them once the rest are done. It stops at any other
// error, wrapping [store.ErrNotFound] if the channel or a video has
// disappeared from the store.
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

	var missing error

	for _, v := range videos {
		length, err := yt.VideoLength(ctx, v.ID)
		if errors.Is(err, youtube.ErrNotFound) {
			missing = errors.Join(missing, err)
			continue
		}

		if err != nil {
			return err
		}

		if err := s.SetLength(ctx, v.ID, length); err != nil {
			return err
		}
	}

	return missing
}

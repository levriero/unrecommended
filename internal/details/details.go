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
// Update reports missing videos together as [youtube.ErrNotFound] errors
// after processing the feed. Other errors stop the update immediately.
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

	var missing []error

	for _, v := range videos {
		length, err := yt.VideoLength(ctx, v.ID)
		if errors.Is(err, youtube.ErrNotFound) {
			missing = append(missing, err)
			continue
		}

		if err != nil {
			return err
		}

		if err := s.SetLength(ctx, v.ID, length); err != nil {
			return err
		}
	}

	return errors.Join(missing...)
}

package channels

import (
	"context"
	"errors"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

func (m *Manager) updateDetails(ctx context.Context, c store.Channel) error {
	videos, err := m.Store.VideosWithoutLength(ctx, c.ID)
	if err != nil {
		return err
	}

	if c.Picture != "" && len(videos) == 0 {
		return nil
	}

	picture, err := m.YouTube.ChannelPicture(ctx, c.ID)
	if err != nil {
		return err
	}

	if err := m.Store.SetPicture(ctx, c.ID, picture); err != nil {
		return err
	}

	var missing []error

	for _, v := range videos {
		length, err := m.YouTube.VideoLength(ctx, v.ID)
		if errors.Is(err, youtube.ErrNotFound) {
			missing = append(missing, err)
			continue
		}

		if err != nil {
			return err
		}

		if err := m.Store.SetLength(ctx, v.ID, length); err != nil {
			return err
		}
	}

	return errors.Join(missing...)
}

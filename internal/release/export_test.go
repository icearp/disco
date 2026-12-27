package release

import (
	"context"
	"io"
)

// UnpackAtMost is Unpack with another limit than MaxArchiveBytes.
func (a Archive) UnpackAtMost(ctx context.Context, key string, archive io.ReadSeeker, to io.Writer, most int64) error {
	return a.unpack(ctx, key, archive, to, most)
}

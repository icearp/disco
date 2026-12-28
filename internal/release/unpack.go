package release

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
)

var (
	// ErrArchive is the error for an archive that is not the one of the manifest, or that
	// does not hold what the manifest says.
	ErrArchive = errors.New("the archive is not the one that the manifest names")

	// ErrTooLarge is the error for an archive over MaxArchiveBytes, packed or unpacked.
	ErrTooLarge = errors.New("the archive is too large")
)

// MaxArchiveBytes is the most bytes that an archive may have, the most that it may unpack
// to, and the most that the executable in it may have. Another publisher writes its own
// manifest, so without a limit a small archive could fill the disk.
const MaxArchiveBytes = 512 << 20

// Unpack writes the executable of the plugin with the key to a writer. It reads the
// archive from its start, twice: it unpacks nothing before the SHA-256 of the whole
// archive is the one of the manifest.
//
// The executable is the file disco-<key> at the top of the archive. Nothing else in the
// archive is unpacked, and an archive with a link or with a path that points outside is
// refused. After an error the caller throws away what was written.
func (a Archive) Unpack(ctx context.Context, key string, archive io.ReadSeeker, to io.Writer) error {
	return a.unpack(ctx, key, archive, to, MaxArchiveBytes)
}

func (a Archive) unpack(ctx context.Context, key string, archive io.ReadSeeker, to io.Writer, most int64) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	sum, err := copyHashed(io.Discard, &limited{ctx: ctx, from: archive, left: most})
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	if sum != a.SHA256 {
		return fmt.Errorf("%w: its SHA-256 is %s, and the manifest has %s", ErrArchive, sum, a.SHA256)
	}
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the archive again: %w", err)
	}
	unpacked, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("%w: it is not a gzip file: %w", ErrArchive, err)
	}
	files := tar.NewReader(&limited{ctx: ctx, from: unpacked, left: most})
	// The holes of a sparse file are not in the archive: the tar reader makes them, so what
	// comes out of it needs the limit as well.
	sum, err = copyExecutable("disco-"+key, files, &limited{ctx: ctx, from: files, left: most}, to)
	if err != nil {
		return err
	}
	if sum != a.ExecutableSHA256 {
		return fmt.Errorf("%w: the SHA-256 of the executable in it is %s, and the manifest has %s", ErrArchive, sum, a.ExecutableSHA256)
	}
	return nil
}

// copyExecutable copies the one file with the name from content, which reads the file that
// files is at, and returns its SHA-256.
func copyExecutable(name string, files *tar.Reader, content io.Reader, to io.Writer) (sum string, err error) {
	for {
		file, err := files.Next()
		switch {
		case errors.Is(err, io.EOF) && sum == "":
			return "", fmt.Errorf("%w: it has no file %s at its top", ErrArchive, name)
		case errors.Is(err, io.EOF):
			return sum, nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return "", fmt.Errorf("unpack the archive: %w", err)
		case err != nil:
			return "", fmt.Errorf("%w: it cannot be unpacked: %w", ErrArchive, err)
		case file.Typeflag == tar.TypeSymlink, file.Typeflag == tar.TypeLink, !filepath.IsLocal(file.Name):
			return "", fmt.Errorf("%w: it has the link or the path outside %q", ErrArchive, file.Name)
		case path.Clean(file.Name) != name:
			continue
		case file.Typeflag != tar.TypeReg:
			return "", fmt.Errorf("%w: %s in it is not a regular file", ErrArchive, name)
		case sum != "":
			return "", fmt.Errorf("%w: it has the file %s twice", ErrArchive, name)
		}
		if sum, err = copyHashed(to, content); err != nil {
			return "", fmt.Errorf("unpack %s: %w", name, err)
		}
	}
}

// copyHashed copies everything, and returns its SHA-256 in lower-case hexadecimal.
func copyHashed(to io.Writer, from io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(hash, to), from); err != nil {
		return "", err //nolint:wrapcheck // the callers say what was copied
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// limited reads until the context ends or more than left bytes have come. Either is an
// error, where io.LimitedReader ends as a file does that is shorter.
type limited struct {
	ctx  context.Context //nolint:containedctx // it is the context of one call of Unpack
	from io.Reader
	left int64
}

func (l *limited) Read(into []byte) (int, error) {
	if err := l.ctx.Err(); err != nil {
		return 0, err //nolint:wrapcheck // the callers say what was read
	}
	count, err := l.from.Read(into)
	if l.left -= int64(count); l.left < 0 {
		return 0, ErrTooLarge
	}
	return count, err //nolint:wrapcheck // a reader passes on what its reader says
}

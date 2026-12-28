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
	// ErrArchive is the error for an archive whose SHA-256 is not the one of the manifest.
	ErrArchive = errors.New("the archive is not the one that the manifest names")

	// ErrContent is the error for an archive that the manifest does name, and that is not
	// what a release must hold.
	ErrContent = errors.New("the archive does not hold the plugin that its manifest describes")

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
	sum, err := copyHashed(io.Discard, atMost(most, fromFile(ctx, archive)))
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	if sum != a.SHA256 {
		return fmt.Errorf("%w: its SHA-256 is %s, and the manifest has %s", ErrArchive, sum, a.SHA256)
	}
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the archive again: %w", err)
	}
	sum, err = copyExecutable(ctx, "disco-"+key, archive, to, most)
	if _, failed := errors.AsType[outside](err); failed || errors.Is(err, ErrTooLarge) {
		return fmt.Errorf("unpack the archive: %w", err)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrContent, err)
	}
	if sum != a.ExecutableSHA256 {
		return fmt.Errorf("%w: the SHA-256 of the executable in it is %s, and the manifest has %s", ErrContent, sum, a.ExecutableSHA256)
	}
	return nil
}

// copyExecutable copies the one file with the name out of an archive, and returns its
// SHA-256.
func copyExecutable(ctx context.Context, name string, archive io.Reader, to io.Writer, most int64) (sum string, err error) {
	unpacked, err := gzip.NewReader(fromFile(ctx, archive))
	if err != nil {
		return "", fmt.Errorf("it is not a gzip file: %w", err)
	}
	files := tar.NewReader(atMost(most, unpacked))
	// The holes of a sparse file are not in the archive: the tar reader makes them, so what
	// comes out of it needs the limit and the context as well.
	content := atMost(most, until(ctx, files))
	for {
		file, err := files.Next()
		switch {
		case errors.Is(err, io.EOF) && sum == "":
			return "", fmt.Errorf("it has no file %s at its top", name)
		case errors.Is(err, io.EOF):
			return sum, nil
		case err != nil:
			return "", fmt.Errorf("it is no whole tar file: %w", err)
		case file.Typeflag == tar.TypeSymlink, file.Typeflag == tar.TypeLink, !filepath.IsLocal(file.Name):
			return "", fmt.Errorf("it has the link or the path outside %q", file.Name)
		case path.Clean(file.Name) != name:
			continue
		case file.Typeflag != tar.TypeReg:
			return "", fmt.Errorf("%s in it is not a regular file", name)
		case sum != "":
			return "", fmt.Errorf("it has the file %s twice", name)
		}
		if sum, err = copyHashed(to, content); err != nil {
			return "", fmt.Errorf("copy %s out of it: %w", name, err)
		}
	}
}

// copyHashed copies everything, and returns its SHA-256 in lower-case hexadecimal.
func copyHashed(to io.Writer, content io.Reader) (string, error) {
	hash := sha256.New()
	write := writer(func(text []byte) (int, error) {
		count, err := to.Write(text)
		return count, asOutside(err)
	})
	if _, err := io.Copy(io.MultiWriter(hash, write), content); err != nil {
		return "", err //nolint:wrapcheck // the callers say what was copied
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// outside is an error that says nothing of what the archive holds: one of the file that
// it is read from or of the one that is written, or the end of the context.
type outside struct{ error }

func (o outside) Unwrap() error { return o.error }

// asOutside returns an error as one from outside. The end of a file is none.
func asOutside(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	return outside{err}
}

type (
	reader func([]byte) (int, error)
	writer func([]byte) (int, error)
)

func (r reader) Read(into []byte) (int, error)  { return r(into) }
func (w writer) Write(text []byte) (int, error) { return w(text) }

// until reads until the context ends.
func until(ctx context.Context, source io.Reader) io.Reader {
	return reader(func(into []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, outside{err}
		}
		return source.Read(into)
	})
}

// fromFile reads the file of an archive.
func fromFile(ctx context.Context, file io.Reader) io.Reader {
	return until(ctx, reader(func(into []byte) (int, error) {
		count, err := file.Read(into)
		return count, asOutside(err)
	}))
}

// atMost gives ErrTooLarge once more bytes have come, where io.LimitReader ends as a file
// does that is shorter.
func atMost(left int64, source io.Reader) io.Reader {
	return reader(func(into []byte) (int, error) {
		count, err := source.Read(into)
		if left -= int64(count); left < 0 {
			return 0, ErrTooLarge
		}
		return count, err //nolint:wrapcheck // a reader passes on what its reader says
	})
}

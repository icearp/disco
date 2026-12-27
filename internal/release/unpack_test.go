package release_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"

	"github.com/icearp/disco/internal/release"
)

// file is one entry of an archive.
type file struct {
	name, content string
	kind          byte
}

func sumOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// pack makes an archive of the files, and what a manifest says of it where the
// executable has the content.
func pack(t *testing.T, executable string, files ...file) ([]byte, release.Archive) {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	archive := tar.NewWriter(zipped)
	for _, one := range files {
		header := &tar.Header{Name: one.name, Typeflag: one.kind, Mode: 0o755, Size: int64(len(one.content))}
		if one.kind == tar.TypeSymlink || one.kind == tar.TypeLink {
			header.Linkname = "/etc/hostname"
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(one.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return packed.Bytes(), release.Archive{SHA256: sumOf(packed.Bytes()), ExecutableSHA256: sumOf([]byte(executable))}
}

const program = "the program"

// docs/architecture.md, "Installing and verifying a plugin": the core checks the
// archive's SHA-256 against the manifest and unpacks only the one executable.
func TestUnpackTheExecutable(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"disco-zoo", "./disco-zoo"} {
		packed, archive := pack(t, program,
			file{"LICENSE", "a licence", tar.TypeReg}, file{"../../outside", "x", tar.TypeReg}, file{"licences/disco-zoo", "y", tar.TypeReg},
			file{name, program, tar.TypeReg}, file{"NOTICE", "a notice", tar.TypeReg})
		var got bytes.Buffer
		if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(packed), &got); err != nil {
			t.Fatalf("Unpack of %s gave the error %v", name, err)
		}
		if got.String() != program {
			t.Errorf("Unpack of %s wrote %q", name, got.String())
		}
	}
}

func TestAnArchiveThatIsRefused(t *testing.T) {
	t.Parallel()

	executable := file{"disco-zoo", program, tar.TypeReg}
	for name, files := range map[string][]file{
		"AnotherExecutable": {{"disco-zoo", "another program", tar.TypeReg}},
		"NoExecutable":      {{"LICENSE", "a licence", tar.TypeReg}},
		"InAFolder":         {{"bin/disco-zoo", program, tar.TypeReg}},
		"OfAnotherPlugin":   {{"disco-farm", program, tar.TypeReg}},
		"Twice":             {executable, executable},
		"TwiceTheLastWrong": {executable, {"./disco-zoo", "", tar.TypeReg}},
		"ALink":             {{"disco-zoo", "", tar.TypeSymlink}},
		"AHardLink":         {{"disco-zoo", "", tar.TypeLink}},
		"AFolder":           {{"disco-zoo", "", tar.TypeDir}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A link has no content, so it must be refused also where the manifest names
			// the SHA-256 of nothing.
			for _, named := range []string{program, ""} {
				packed, archive := pack(t, named, files...)
				if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(packed), &bytes.Buffer{}); !errors.Is(err, release.ErrArchive) {
					t.Errorf("Unpack gave the error %v, want release.ErrArchive", err)
				}
			}
		})
	}
	t.Run("NotGzip", func(t *testing.T) {
		t.Parallel()
		archive := release.Archive{SHA256: sumOf([]byte(program)), ExecutableSHA256: sumOf([]byte(program))}
		if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader([]byte(program)), &bytes.Buffer{}); !errors.Is(err, release.ErrArchive) {
			t.Errorf("Unpack gave the error %v, want release.ErrArchive", err)
		}
	})
}

// An archive that is not the one of the manifest is refused before a byte of it is
// unpacked, also where the executable in it is the right one.
func TestAnAlteredArchiveIsNotUnpacked(t *testing.T) {
	t.Parallel()

	_, archive := pack(t, program, file{"disco-zoo", program, tar.TypeReg})
	altered, _ := pack(t, program, file{"disco-zoo", program, tar.TypeReg}, file{"more", "", tar.TypeReg})
	var got bytes.Buffer
	if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(altered), &got); !errors.Is(err, release.ErrArchive) {
		t.Errorf("Unpack gave the error %v, want release.ErrArchive", err)
	}
	if got.Len() > 0 {
		t.Errorf("Unpack wrote %q", got.String())
	}
}

// An archive is refused that is over the limit, or that unpacks to more, also where what
// is too large is a file that is not unpacked. One of exactly the limit is not.
func TestTheSizeOfAnArchive(t *testing.T) {
	t.Parallel()

	large := string(make([]byte, 100_000))
	for name, files := range map[string][]file{
		"TheExecutable": {{"disco-zoo", large, tar.TypeReg}},
		"AnotherFile":   {{"disco-zoo", program, tar.TypeReg}, {"LICENSE", large, tar.TypeReg}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			packed, archive := pack(t, files[0].content, files...)
			zipped, err := gzip.NewReader(bytes.NewReader(packed))
			if err != nil {
				t.Fatal(err)
			}
			unpacked, err := io.Copy(io.Discard, zipped) //nolint:gosec // the test made the archive
			if err != nil {
				t.Fatal(err)
			}
			try := func(archive release.Archive, most int64) error {
				return archive.UnpackAtMost(t.Context(), "zoo", bytes.NewReader(packed), &bytes.Buffer{}, most)
			}
			if err := try(archive, unpacked); err != nil {
				t.Errorf("a limit of just what it unpacks to gave the error %v", err)
			}
			if err := try(archive, unpacked-1); !errors.Is(err, release.ErrTooLarge) {
				t.Errorf("a limit of a byte less gave the error %v, want release.ErrTooLarge", err)
			}
			// The archive is another one than the manifest names, so an error of its size
			// comes from the reading before it is unpacked.
			another := release.Archive{SHA256: sumA, ExecutableSHA256: archive.ExecutableSHA256}
			if err := try(another, int64(len(packed))-1); !errors.Is(err, release.ErrTooLarge) {
				t.Errorf("a limit of a byte less than the archive has gave the error %v, want release.ErrTooLarge", err)
			}
		})
	}
}

func TestUnpackStopsWithItsContext(t *testing.T) {
	t.Parallel()

	packed, archive := pack(t, program, file{"disco-zoo", program, tar.TypeReg})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := archive.Unpack(ctx, "zoo", bytes.NewReader(packed), &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Unpack gave the error %v, want context.Canceled", err)
	}
}

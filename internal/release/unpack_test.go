package release_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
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

func zip(t *testing.T, content []byte) []byte {
	t.Helper()
	var zipped bytes.Buffer
	writer := gzip.NewWriter(&zipped)
	_, err := writer.Write(content)
	if err = errors.Join(err, writer.Close()); err != nil {
		t.Fatal(err)
	}
	return zipped.Bytes()
}

const program = "the program"

// docs/architecture.md, "Installing and verifying a plugin": the core checks the
// archive's SHA-256 against the manifest and unpacks only the one executable.
func TestUnpackTheExecutable(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"disco-zoo", "./disco-zoo"} {
		packed, archive := pack(t, program,
			file{"LICENSE", "a licence", tar.TypeReg}, file{"licences/", "", tar.TypeDir}, file{"licences/disco-zoo", "y", tar.TypeReg},
			file{name, program, tar.TypeReg}, file{"NOTICE", "a notice", tar.TypeReg})
		var got bytes.Buffer
		read := bytes.NewReader(packed)
		if _, err := read.Seek(0, io.SeekEnd); err != nil {
			t.Fatal(err)
		}
		if err := archive.Unpack(t.Context(), "zoo", read, &got); err != nil {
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
		"ALinkBeside":       {executable, {"evil", "", tar.TypeSymlink}},
		"AHardLinkBeside":   {executable, {"evil", "", tar.TypeLink}},
		"APathOutside":      {executable, {"../evil", "x", tar.TypeReg}},
		"AnAbsolutePath":    {executable, {"/evil", "x", tar.TypeReg}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A link has no content, so it must be refused also where the manifest names
			// the SHA-256 of nothing.
			for _, named := range []string{program, ""} {
				packed, archive := pack(t, named, files...)
				if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(packed), &bytes.Buffer{}); !errors.Is(err, release.ErrContent) {
					t.Errorf("Unpack gave the error %v, want release.ErrContent", err)
				}
			}
		})
	}
	random := make([]byte, 100_000)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	whole, _ := pack(t, program, file{"disco-zoo", string(random), tar.TypeReg})
	for name, content := range map[string][]byte{
		"NotGzip": []byte(program), "Nothing": {}, "CutOffAtItsStart": whole[:100], "CutOffInTheExecutable": whole[:len(whole)/2], "NotTar": zip(t, []byte(strings.Repeat("text", 1000))),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			archive := release.Archive{SHA256: sumOf(content), ExecutableSHA256: sumOf([]byte(program))}
			if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(content), &bytes.Buffer{}); !errors.Is(err, release.ErrContent) {
				t.Errorf("Unpack gave the error %v, want release.ErrContent", err)
			}
		})
	}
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

// sparse makes an archive whose executable has a size and no content: a tar file can say
// that a file is one hole, and the reader fills it with zeros.
func sparse(t *testing.T, size string) ([]byte, release.Archive) {
	t.Helper()
	var made bytes.Buffer
	archive := tar.NewWriter(&made)
	// The writer of the standard library leaves out the records of a sparse file, so they
	// are written with one letter changed, and that is changed back.
	records := map[string]string{"GNX.sparse.major": "1", "GNX.sparse.minor": "0", "GNX.sparse.name": "disco-zoo", "GNX.sparse.realsize": size}
	content := make([]byte, 512)
	copy(content, "0\n")
	err := archive.WriteHeader(&tar.Header{Name: "disco-zoo", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(content)), PAXRecords: records, Format: tar.FormatPAX})
	if err != nil {
		t.Fatal(err)
	}
	_, err = archive.Write(content)
	if err = errors.Join(err, archive.Close()); err != nil {
		t.Fatal(err)
	}
	packed := zip(t, bytes.ReplaceAll(made.Bytes(), []byte("GNX.sparse"), []byte("GNU.sparse")))
	return packed, release.Archive{SHA256: sumOf(packed), ExecutableSHA256: sumA}
}

// The size of a sparse file is none of the bytes in the archive, and is limited too.
func TestASparseExecutable(t *testing.T) {
	t.Parallel()

	packed, archive := sparse(t, strconv.Itoa(release.MaxArchiveBytes+1))
	if err := archive.Unpack(t.Context(), "zoo", bytes.NewReader(packed), io.Discard); !errors.Is(err, release.ErrTooLarge) {
		t.Errorf("a file of a byte over the limit gave the error %v, want release.ErrTooLarge", err)
	}

	packed, archive = sparse(t, strconv.Itoa(1<<30))
	ctx, cancel := context.WithCancel(t.Context())
	writer := &cancels{cancel: cancel}
	err := archive.UnpackAtMost(ctx, "zoo", bytes.NewReader(packed), writer, 1<<30)
	if !errors.Is(err, context.Canceled) || writer.count > 1<<20 {
		t.Errorf("a context that ended while the file was unpacked gave the error %v after %d bytes, want context.Canceled soon", err, writer.count)
	}
}

// cancels calls its function when something is written, and counts the bytes.
type cancels struct {
	cancel func()
	count  int
}

func (c *cancels) Write(text []byte) (int, error) {
	c.cancel()
	c.count += len(text)
	return len(text), nil
}

func TestUnpackStopsWithItsContext(t *testing.T) {
	t.Parallel()

	packed, archive := pack(t, program, file{"disco-zoo", program, tar.TypeReg})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := archive.Unpack(ctx, "zoo", bytes.NewReader(packed), &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Unpack gave the error %v, want context.Canceled", err)
	}

	// An interrupt says nothing of the archive.
	ctx, cancel = context.WithCancel(t.Context())
	again := &readTwice{Reader: bytes.NewReader(packed), second: cancel}
	if err := archive.Unpack(ctx, "zoo", again, &bytes.Buffer{}); !errors.Is(err, context.Canceled) || errors.Is(err, release.ErrContent) {
		t.Errorf("a context that ended once the archive was checked gave the error %v, want context.Canceled alone", err)
	}
}

// readTwice calls its function when it is put back to its start for the second time, and
// gives the error from then on where it has one.
type readTwice struct {
	*bytes.Reader

	seeks  int
	second func()
	err    error
}

func (r *readTwice) Seek(offset int64, whence int) (int64, error) {
	if r.seeks++; r.seeks == 2 {
		r.second()
	}
	return r.Reader.Seek(offset, whence)
}

func (r *readTwice) Read(into []byte) (int, error) {
	if r.seeks >= 2 && r.err != nil {
		return 0, r.err
	}
	return r.Reader.Read(into)
}

// A disk that cannot be read, or that is full, says nothing of the archive.
func TestAFaultThatIsNotTheArchives(t *testing.T) {
	t.Parallel()

	packed, archive := pack(t, program, file{"disco-zoo", program, tar.TypeReg})
	fault := errors.New("a fault of the disk")
	unread := &readTwice{Reader: bytes.NewReader(packed), second: func() {}, err: fault}
	for name, err := range map[string]error{
		"reading": archive.Unpack(t.Context(), "zoo", unread, &bytes.Buffer{}),
		"writing": archive.Unpack(t.Context(), "zoo", bytes.NewReader(packed), full{fault}),
	} {
		if !errors.Is(err, fault) || errors.Is(err, release.ErrArchive) || errors.Is(err, release.ErrContent) {
			t.Errorf("a fault in %s gave the error %v, want that fault alone", name, err)
		}
	}
}

// full is a writer that takes nothing.
type full struct{ err error }

func (f full) Write([]byte) (int, error) { return 0, f.err }

package plugin

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
)

// jsonLinesName is the name of the transport every plugin speaks.
const jsonLinesName = "jsonl"

// maxLineBytes is the longest line either side accepts, without its line end: a record
// of MaxRecordBytes and an allowance for the envelope around it.
const maxLineBytes = MaxRecordBytes + 1<<10

// errProtocol is the error of a line that the wire's rules do not allow.
var errProtocol = errors.New("the wire protocol was broken")

// errLineTooLong is the error of a line longer than maxLineBytes.
var errLineTooLong = errors.New("a line on the wire is too long")

// errCutLine is the error of input that ends in the middle of a line.
var errCutLine = errors.New("the wire ended in the middle of a line")

// jsonLines is the JSON Lines transport: one JSON object on each line, requests from the
// core on the plugin's stdin and answers on its stdout.
type jsonLines struct {
	// log gets the errors that the wire carries only as codes. The default logger of
	// log/slog gets them when it is nil.
	log *slog.Logger
}

func (jsonLines) Name() string { return jsonLinesName }

func (t jsonLines) logger() *slog.Logger {
	if t.log == nil {
		return slog.Default()
	}
	return t.log
}

// newLineScanner returns a scanner over the lines of r. Read its error with scanError.
func newLineScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	// The scanner needs room for the line end as well, to see that the line has ended.
	scanner.Buffer(make([]byte, 0, 64<<10), maxLineBytes+1)
	scanner.Split(wholeLines)
	return scanner
}

// wholeLines splits input into lines at each line feed. Input that ends without a line
// feed is an error and not a last line, because a plugin that dies in the middle of a
// line must not have that line read.
func wholeLines(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if end := bytes.IndexByte(data, '\n'); end >= 0 {
		return end + 1, data[:end], nil
	}
	if atEOF && len(data) > 0 {
		return 0, nil, errCutLine
	}
	return 0, nil, nil
}

// scanError returns why a scanner of newLineScanner stopped, and nil at the clean end of
// its input.
func scanError(lines *bufio.Scanner) error {
	err := lines.Err()
	if errors.Is(err, bufio.ErrTooLong) {
		return fmt.Errorf("%w: the cap is %d bytes", errLineTooLong, maxLineBytes)
	}
	return err //nolint:wrapcheck // the callers say which side was being read
}

// lineWriter writes whole lines, one at a time, from any goroutine.
type lineWriter struct {
	mu sync.Mutex
	to io.Writer
}

// write encodes one request or answer and writes it as a line.
func (w *lineWriter) write(line any) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(line); err != nil {
		return fmt.Errorf("encode a line: %w", err)
	}
	return w.writeLine(buffer.Bytes())
}

// writeRecord writes the line of one record from the record's encoding, so that the
// record is encoded once.
func (w *lineWriter) writeRecord(id int32, key string, encoded []byte) error {
	line := make([]byte, 0, len(encoded)+64)
	line = fmt.Appendf(line, `{"id":%d,%q:`, id, key)
	line = append(line, encoded...)
	line = append(line, '}', '\n')
	return w.writeLine(line)
}

func (w *lineWriter) writeLine(line []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.to.Write(line); err != nil {
		return fmt.Errorf("write a line: %w", err)
	}
	return nil
}

// wireKey returns the key under which a resource or a quota travels. forward hands on
// resources and quotas only.
func wireKey(record Record) string {
	if _, isQuota := record.(Quota); isQuota {
		return keyQuota
	}
	return keyResource
}

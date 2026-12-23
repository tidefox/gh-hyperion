package lane

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// partialLine is how claude begins a line of a half-written message. Only viewers of a running
// turn could use one, and the whole message follows it; they are about half of a stream.
var partialLine = []byte(`{"type":"stream_event"`)

// TrimStream rewrites a closed lane's stream without its partial messages. Every other line
// stays byte for byte and in order, and the file keeps its modification time, which dates a
// message that carries none. It holds the turn lock, so a stream that a turn is still writing
// is left alone. On an error the file is as it was; a lane with no stream is not an error.
func TrimStream(jr *journal.Journal, project, item string) (err error) {
	path, err := jr.File(project, item, StreamExt)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	lockPath, err := jr.File(project, item, ".turn")
	if err != nil {
		return err
	}
	release, err := turnLock(lockPath)
	if err != nil {
		return fmt.Errorf("a turn of %s is still running: %w", item, err)
	}
	defer release()

	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	// Not ending in .jsonl: the journal would list it as an item's.
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".trim-*") // mode 0600
	if err != nil {
		return err
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name()) // gone already once renamed
	}()

	r, w := bufio.NewReaderSize(in, 64<<10), bufio.NewWriterSize(tmp, 64<<10)
	dropped := false
	for {
		line, rerr := r.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		if bytes.HasPrefix(line, partialLine) {
			dropped = true
		} else if _, err := w.Write(line); err != nil {
			return err
		}
		if rerr == io.EOF {
			break
		}
	}
	if !dropped {
		return nil
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(tmp.Name(), time.Time{}, st.ModTime()); err != nil {
		return err
	}
	in.Close() // some systems do not rename over an open file
	return os.Rename(tmp.Name(), path)
}

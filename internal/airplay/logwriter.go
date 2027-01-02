package airplay

import (
	"bytes"
	"io"
	"os"
	"sync"
)

const maxLogFileBytes int64 = 512 * 1024

// cappedLogWriter writes logs to a file while capping its on-disk size to maxBytes.
// When a write would exceed maxBytes, the older half of the file is rotated out at a
// line boundary so recent diagnostic output is preserved without unbounded disk growth.
type cappedLogWriter struct {
	mu       sync.Mutex
	file     *os.File
	size     int64
	maxBytes int64
	closed   bool
}

func newCappedLogWriter(path string, maxBytes int64) (*cappedLogWriter, error) {
	if maxBytes <= 0 {
		maxBytes = maxLogFileBytes
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &cappedLogWriter{
		file:     f,
		maxBytes: maxBytes,
	}, nil
}

func (w *cappedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	origLen := len(p)
	if origLen == 0 {
		return 0, nil
	}
	if w.size+int64(origLen) > w.maxBytes {
		if err := w.rotateLocked(p); err != nil {
			return 0, err
		}
		return origLen, nil
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *cappedLogWriter) rotateLocked(incoming []byte) error {
	maxB := w.maxBytes
	if int64(len(incoming)) >= maxB {
		tail := incoming[int64(len(incoming))-maxB:]
		if nl := bytes.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
			tail = tail[nl+1:]
		}
		if _, err := w.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := w.file.Truncate(0); err != nil {
			return err
		}
		n, err := w.file.Write(tail)
		w.size = int64(n)
		return err
	}

	keepBudget := maxB / 2
	if keepBudget+int64(len(incoming)) > maxB {
		keepBudget = maxB - int64(len(incoming))
	}
	var kept []byte
	if keepBudget > 0 && w.size > 0 {
		readLen := keepBudget
		if readLen > w.size {
			readLen = w.size
		}
		if _, err := w.file.Seek(w.size-readLen, io.SeekStart); err == nil {
			buf := make([]byte, readLen)
			if n, rErr := io.ReadFull(w.file, buf); rErr == nil || rErr == io.EOF || rErr == io.ErrUnexpectedEOF {
				kept = buf[:n]
				if nl := bytes.IndexByte(kept, '\n'); nl >= 0 && nl+1 < len(kept) {
					kept = kept[nl+1:]
				}
			}
		}
	}

	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := w.file.Truncate(0); err != nil {
		return err
	}
	w.size = 0
	if len(kept) > 0 {
		n, err := w.file.Write(kept)
		w.size += int64(n)
		if err != nil {
			return err
		}
	}
	n, err := w.file.Write(incoming)
	w.size += int64(n)
	return err
}

func (w *cappedLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.file.Close()
}

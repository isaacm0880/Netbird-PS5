package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
)

type rotatingLog struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	size    int64
	max     int64
	backups int
}

func openRotatingLog(path string, max int64, backups int) (*rotatingLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &rotatingLog{path: path, file: f, size: st.Size(), max: max, backups: backups}, nil
}

func (r *rotatingLog) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return 0, os.ErrClosed
	}
	if r.size+int64(len(p)) > r.max && r.size > 0 {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingLog) rotate() (result error) {
	if err := r.file.Close(); err != nil {
		return err
	}
	r.file = nil
	defer func() {
		if r.file != nil {
			return
		}
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			result = errors.Join(result, err)
			return
		}
		r.file = f
		if st, err := f.Stat(); err == nil {
			r.size = st.Size()
		}
	}()
	for i := r.backups; i >= 1; i-- {
		dest := fmt.Sprintf("%s.%d", r.path, i)
		if i == r.backups {
			_ = os.Remove(dest)
		}
		src := r.path
		if i > 1 {
			src = fmt.Sprintf("%s.%d", r.path, i-1)
		}
		if err := os.Rename(src, dest); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	r.file = f
	r.size = 0
	return nil
}

func (r *rotatingLog) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

// The file receives each line even when the payload sender disconnects.
type bestEffortTee struct {
	file   io.Writer
	sender io.Writer
}

func (w bestEffortTee) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if w.sender != nil {
		_, _ = w.sender.Write(p)
	}
	return n, err
}

func detachSender() error {
	null, err := os.OpenFile("/dev/null", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	if err := syscall.Dup2(int(null.Fd()), 1); err != nil {
		return err
	}
	return os.Stdin.Close()
}

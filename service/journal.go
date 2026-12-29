package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// journal is a small key-value store in one append-only file: every change adds a line and the last line for a key
// wins. compact rewrites the file with only the current values, which is also how removed text really goes away.
type journal[T any] struct {
	mu   sync.Mutex
	path string
	file *os.File
	data map[string]T
	bad  error // last write error; reported by /healthz
}

type journalLine[T any] struct {
	Key   string `json:"k"`
	Value T      `json:"v"`
}

func openJournal[T any](dir, name string) (*journal[T], error) {
	j := &journal[T]{path: filepath.Join(dir, name), data: map[string]T{}}
	f, err := os.Open(j.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		defer f.Close() // again on errors; harmless after the close below
		r := bufio.NewReader(f)
		for n := 1; ; n++ {
			b, err := r.ReadBytes('\n')
			if err == io.EOF {
				break // a last line without its newline was cut off by a crash; it was never confirmed to anyone
			}
			if err != nil {
				return nil, err
			}
			var l journalLine[T]
			if err := json.Unmarshal(b, &l); err != nil {
				return nil, fmt.Errorf("%s line %d is damaged: %w", name, n, err)
			}
			j.data[l.Key] = l.Value
		}
		f.Close() // compact replaces this file, which Windows refuses while it is open
	}
	return j, j.compact()
}

func (j *journal[T]) get(k string) (T, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	v, ok := j.data[k]
	return v, ok
}

func (j *journal[T]) set(k string, v T) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.bad != nil { // the last write may have left half a line behind
		if err := j.compactLocked(); err != nil {
			return err
		}
	}
	b, err := json.Marshal(journalLine[T]{k, v})
	if err != nil {
		return err
	}
	if _, err = j.file.Write(append(b, '\n')); err == nil {
		err = j.file.Sync()
	}
	j.bad = err
	if err != nil {
		return err
	}
	j.data[k] = v
	return nil
}

// each calls f for a snapshot of all values, so f may call set.
func (j *journal[T]) each(f func(k string, v T)) {
	j.mu.Lock()
	copied := make(map[string]T, len(j.data))
	for k, v := range j.data {
		copied[k] = v
	}
	j.mu.Unlock()
	for k, v := range copied {
		f(k, v)
	}
}

func (j *journal[T]) size() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.data)
}

func (j *journal[T]) health() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.bad
}

func (j *journal[T]) compact() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.compactLocked()
}

func (j *journal[T]) compactLocked() error {
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for k, v := range j.data {
		if err == nil {
			err = enc.Encode(journalLine[T]{k, v})
		}
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if j.file != nil {
		_ = j.file.Close()
	}
	if err := os.Rename(tmp, j.path); err != nil {
		return err
	}
	j.file, err = os.OpenFile(j.path, os.O_APPEND|os.O_WRONLY, 0o600)
	j.bad = err
	return err
}

// drop forgets values; the lines leave the file at the next compact.
func (j *journal[T]) drop(old func(T) bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for k, v := range j.data {
		if old(v) {
			delete(j.data, k)
		}
	}
}

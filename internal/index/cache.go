package index

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/weeisc/phplsp/internal/document"
)

// Cache only disk-derived declarations and search tokens. Bump the format
// version when extraction semantics or serialized fields change.
type cacheEntry struct {
	Digest  [32]byte
	Symbols *fileSymbols
}

func workspaceCachePath(dir, root string, enc document.Encoding) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, fmt.Sprintf("v21-%x-%s.gob", sha256.Sum256([]byte(root)), enc))
}

func loadCache(ctx context.Context, path string) map[string]cacheEntry {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	entries := make(map[string]cacheEntry)
	dec := gob.NewDecoder(bufio.NewReader(f))
	for ctx.Err() == nil {
		var uri string
		var entry cacheEntry
		err := dec.Decode(&uri)
		if err == io.EOF {
			return entries
		}
		if err != nil || dec.Decode(&entry) != nil {
			return nil
		}
		entries[uri] = entry
	}
	return nil
}

func saveCache(ctx context.Context, path string, entries map[string]cacheEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "index-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	buf := bufio.NewWriterSize(f, 64*1024)
	enc := gob.NewEncoder(buf)
	for uri, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := enc.Encode(uri); err != nil {
			return err
		}
		if err := enc.Encode(entry); err != nil {
			return err
		}
	}
	if err := buf.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// SPDX-License-Identifier: MPL-2.0
package guix

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// FilesDigest hashes bytes before JSON encoding: Go strings can contain binary
// files, whereas JSON strings cannot represent arbitrary invalid UTF-8 bytes.
func FilesDigest(files map[string]string) string {
	hashes := make(map[string]string, len(files))
	for name, contents := range files {
		h := sha256.Sum256([]byte(contents))
		hashes[name] = hex.EncodeToString(h[:])
	}
	b, _ := json.Marshal(hashes)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ReadSources snapshots a directory or tar.gz into operation-local memory. No
// consumer writes generated drivers into the shared input directory.
func ReadSources(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	put := func(name string, data []byte) error {
		if !ValidSourcePath(name) {
			return fmt.Errorf("invalid or reserved source path %q", name)
		}
		if _, exists := files[name]; exists {
			return fmt.Errorf("duplicate source path %q", name)
		}
		files[name] = string(data)
		return nil
	}
	if info.IsDir() {
		err = filepath.WalkDir(path, func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("source must be a regular file: %s", name)
			}
			relative, err := filepath.Rel(path, name)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			return put(relative, data)
		})
	} else {
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil, openErr
		}
		defer file.Close()
		compressed, gzipErr := gzip.NewReader(file)
		if gzipErr != nil {
			return nil, fmt.Errorf("sources must be a directory or tar.gz archive: %w", gzipErr)
		}
		defer compressed.Close()
		archive := tar.NewReader(compressed)
		for {
			header, nextErr := archive.Next()
			if nextErr == io.EOF {
				break
			}
			if nextErr != nil {
				return nil, nextErr
			}
			if header.Typeflag == tar.TypeDir {
				if header.Name != "./" && header.Name != "." && !ValidSourcePath(filepath.Clean(header.Name)) {
					return nil, fmt.Errorf("invalid archive directory %q", header.Name)
				}
				continue
			}
			if header.Typeflag != tar.TypeReg {
				return nil, fmt.Errorf("archive entry must be a regular file: %q", header.Name)
			}
			name := header.Name
			// Conventional tar archives prefix regular entries with ./.
			if len(name) > 2 && name[:2] == "./" {
				name = name[2:]
			}
			data, readErr := io.ReadAll(archive)
			if readErr != nil {
				return nil, readErr
			}
			if err := put(name, data); err != nil {
				return nil, err
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	return files, nil
}

// StageSources publishes a content-addressed snapshot atomically. Snapshots are
// shared and retained: deleting one descriptor must not invalidate another leaf.
func StageSources(root string, files map[string]string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	destination := filepath.Join(root, FilesDigest(files))
	if _, err := os.Stat(destination); err == nil {
		return destination, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	temp, err := os.MkdirTemp(root, ".staging-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	for name, contents := range files {
		if !ValidSourcePath(name) {
			return "", fmt.Errorf("invalid or reserved source path %q", name)
		}
		path := filepath.Join(temp, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(contents), 0400); err != nil {
			return "", err
		}
	}
	if err := os.Rename(temp, destination); err != nil {
		// A concurrent publisher may have installed the same immutable snapshot.
		if _, statErr := os.Stat(destination); statErr != nil {
			return "", err
		}
	}
	return destination, nil
}

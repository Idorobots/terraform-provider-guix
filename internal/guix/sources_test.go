// SPDX-License-Identifier: MPL-2.0
package guix

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestSourcesSnapshots(t *testing.T) {
	files := map[string]string{"module.scm": "source", "assets/binary": string([]byte{0, 255, 254, 128})}
	root := t.TempDir()
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			path, err := StageSources(root, files)
			if err != nil {
				t.Error(err)
				return
			}
			snapshot, err := ReadSources(path)
			if err != nil || FilesDigest(snapshot) != FilesDigest(files) {
				t.Errorf("snapshot mismatch: %v", err)
			}
			source := Source{Configuration: "OS", Files: snapshot}
			dir, err := workspace(source)
			if err != nil {
				t.Error(err)
				return
			}
			defer os.RemoveAll(dir)
			if _, err := os.Stat(filepath.Join(path, "configuration.scm")); !os.IsNotExist(err) {
				t.Error("consumer wrote a driver into shared sources")
			}
		})
	}
	workers.Wait()
	if FilesDigest(map[string]string{"binary": string([]byte{255})}) == FilesDigest(map[string]string{"binary": string([]byte{254})}) {
		t.Fatal("invalid UTF-8 bytes collide")
	}
	if (Source{Files: map[string]string{"binary": string([]byte{255})}}).Digest() == (Source{Files: map[string]string{"binary": string([]byte{254})}}).Digest() {
		t.Fatal("binary build inputs collide")
	}
}
func TestArchiveSources(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  byte
		valid bool
	}{
		{"./assets/binary", tar.TypeReg, true},
		{"../escape", tar.TypeReg, false},
		{"/absolute", tar.TypeReg, false},
		{"configuration.scm", tar.TypeReg, false},
		{"link", tar.TypeSymlink, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sources.tar.gz")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			compressed := gzip.NewWriter(file)
			archive := tar.NewWriter(compressed)
			data := string([]byte{0, 255, 128})
			size := int64(len(data))
			if tc.kind != tar.TypeReg {
				size = 0
			}
			if err := archive.WriteHeader(&tar.Header{Name: tc.name, Typeflag: tc.kind, Mode: 0600, Size: size, Linkname: "/outside"}); err != nil {
				t.Fatal(err)
			}
			if size != 0 {
				if _, err := archive.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			if err := compressed.Close(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			files, err := ReadSources(path)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t error=%v", tc.valid, err)
			}
			if tc.valid && files["assets/binary"] != data {
				t.Fatal("archive bytes changed")
			}
		})
	}
}

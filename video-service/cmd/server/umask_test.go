//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The package's init has set the umask, so files and directories created with
// the usual 0644 and 0755, as ffmpeg does for segments and clips, give other
// users no access.
func TestUmaskClosesNewFilesToOthers(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(file, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "cam1")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]os.FileMode{file: 0o640, sub: 0o750} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o; want %o", filepath.Base(path), got, want)
		}
	}
}

//go:build unix

package main

import "syscall"

// recordingUmask removes all access for other users, and write access for the
// group, from every file and directory video-service creates. It is set
// process-wide, so ffmpeg, which inherits it, writes its MPEG-TS segments and
// MP4 clips 0640 instead of 0644, and new directories become 0750. It does not
// change directories that already exist, such as a volume's mount point.
const recordingUmask = 0o027

// init sets recordingUmask before main runs (gosec G301/G302). Go also
// runs it before this package's tests, so umask_test.go checks the mask the
// service really starts with. Windows has no umask and does not build this file.
func init() {
	syscall.Umask(recordingUmask)
}

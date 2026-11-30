//go:build netbsd

package server

import (
	"errors"

	"golang.org/x/sys/unix"
)

// openErrEFTYPEIsSymlink reports whether O_NOFOLLOW failed because name is a
// symlink. NetBSD returns EFTYPE for that case. EFTYPE is also used for other
// type mismatches, so the descriptor stat has to confirm a symlink.
func openErrEFTYPEIsSymlink(dirfd int, name string, err error) bool {
	if !errors.Is(err, unix.EFTYPE) {
		return false
	}
	var st unix.Stat_t
	if fstatatNoFollow(dirfd, name, &st) != nil {
		return false
	}
	return st.Mode&unix.S_IFMT == unix.S_IFLNK
}

//go:build unix && !netbsd

package server

func openErrEFTYPEIsSymlink(dirfd int, name string, err error) bool {
	return false
}

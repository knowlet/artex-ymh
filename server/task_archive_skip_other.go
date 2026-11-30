//go:build !unix

package server

func resetArchiveSkipState() {
	resetArchiveSkipPaths()
}

func archivePathRecheckSkipped(error) bool {
	return false
}

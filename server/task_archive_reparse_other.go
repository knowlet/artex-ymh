//go:build !windows

package server

func platformArchiveReparse(path string) (uint32, bool, error) {
	return 0, false, nil
}

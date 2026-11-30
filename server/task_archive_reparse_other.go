//go:build !windows

package server

func platformArchiveReparse(path string) (archiveFreshStat, error) {
	return archiveFreshStat{}, nil
}

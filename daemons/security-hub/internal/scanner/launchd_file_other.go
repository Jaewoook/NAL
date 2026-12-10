//go:build !darwin && !linux

package scanner

import "os"

func unixFileOwner(os.FileInfo) (uint32, bool) {
	return 0, false
}

func openLaunchdPlist(string) (*os.File, error) {
	return nil, os.ErrInvalid
}

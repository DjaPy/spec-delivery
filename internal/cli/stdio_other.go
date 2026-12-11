//go:build !unix

package cli

import "os"

func ownedStdio(file *os.File) (stdioFile, error) {
	return stdioFile{File: file, cleanup: func() {}}, nil
}

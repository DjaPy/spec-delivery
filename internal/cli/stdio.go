package cli

import (
	"io"
	"os"
)

type stdioFile struct {
	*os.File
	cleanup func()
}

// Переданные Cobra потоки уже принадлежат вызывающему коду; подготовка нужна
// только для унаследованных стандартных дескрипторов процесса.
func inheritStream(stream any, inherited *os.File) (stdioFile, error) {
	if file, ok := stream.(*os.File); ok && file == inherited {
		return ownedStdio(file)
	}
	return stdioFile{cleanup: func() {}}, nil
}

func closeCommandStream(stream any) {
	if closer, ok := stream.(io.Closer); ok {
		_ = closer.Close()
	}
}

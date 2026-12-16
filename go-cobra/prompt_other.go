//go:build !unix && !windows

package kitupcobra

func (f promptFile) Read(p []byte) (int, error) {
	return f.file.Read(p)
}

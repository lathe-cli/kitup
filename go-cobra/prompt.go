package kitupcobra

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
)

func promptInput(ctx context.Context, in io.Reader) io.Reader {
	if ctx == nil || ctx.Done() == nil {
		return in
	}
	if file, ok := in.(*os.File); ok {
		in = promptFile{ctx, file}
	}
	return promptReader{ctx, bufio.NewReader(in)}
}

type promptFile struct {
	ctx  context.Context
	file *os.File
}

type promptReader struct {
	ctx context.Context
	in  *bufio.Reader
}

func (r promptReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	_, err := r.in.Peek(1)
	if canceled := r.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	if err != nil {
		return 0, err
	}
	available, _ := r.in.Peek(r.in.Buffered())
	if end := bytes.IndexByte(available, '\n'); end >= 0 {
		p = p[:min(len(p), end+1)]
	}
	return r.in.Read(p)
}

//go:build !windows

package main

import (
	"errors"
	"image"
)

func shellThumb(path string, size int) (image.Image, error) {
	return nil, errors.New("thumbnails only on Windows")
}

func thumbJPEG(p string) ([]byte, error) { return makeThumbJPEG(p) }

//go:build !linux

package main

import "errors"

func OpenFB(_ string) (*Framebuffer, error) {
	return nil, errors.New("linux /dev/fb0 unavailable on this OS")
}

func (fb *Framebuffer) Close()   {}
func (fb *Framebuffer) Wake()    {}
func (fb *Framebuffer) Sleep()   {}
func (fb *Framebuffer) Present() {}
func IsLidClosed() bool          { return false }

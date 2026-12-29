//go:build !windows

package imageviewer

import "image"

func decodeWithWIC(_ []byte, _ string) (*image.RGBA, string, error) {
	return nil, "", ErrUnsupportedFormat
}

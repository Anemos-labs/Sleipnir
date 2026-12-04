//go:build !unix

package checkpoint

import "io/fs"

// ownerOf returns no ownership metadata on platforms without ownership support.
func ownerOf(fs.FileInfo) *owner { return nil }

// chownPath leaves ownership unchanged on platforms without ownership support.
func chownPath(string, *owner) {}

// fileID would name a file whatever its path; here nothing does, so a moved file is not recognized and a rewind leaves it where it is.
type fileID struct{}

// idOf returns the identity that names no file.
func idOf(fs.FileInfo) fileID { return fileID{} }

// Package output owns newly-created command artifacts through publication.
package output

import (
	"errors"
	"io"
	"os"
)

// Create writes a new file exclusively and removes incomplete output. The
// caller may keep the file identity to roll it back if later work fails.
func Create(path string, mode os.FileMode, write func(io.Writer) error) (os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, f.Close(), os.Remove(path))
	}
	if err := errors.Join(write(f), f.Close()); err != nil {
		RemoveOnError(path, info, &err)
		return nil, err
	}
	return info, nil
}

// RemoveOnError is deferred with a pointer to the operation's named error.
// A later failure rolls back only a path still referring to the created file.
func RemoveOnError(path string, info os.FileInfo, result *error) {
	if *result == nil {
		return
	}
	current, err := os.Lstat(path)
	if err == nil && os.SameFile(info, current) {
		err = os.Remove(path)
	}
	if err != nil && !os.IsNotExist(err) {
		*result = errors.Join(*result, err)
	}
}

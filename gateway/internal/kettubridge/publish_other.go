//go:build !windows

package kettubridge

import "os"

// The caller removes the temporary name after successful publication too.
func publishNew(tmp, path string) error {
	return os.Link(tmp, path)
}

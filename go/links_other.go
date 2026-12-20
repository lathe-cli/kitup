//go:build !unix && !windows

package kitup

import "os"

func hasSingleLink(_ string, _ os.FileInfo) bool {
	return false
}

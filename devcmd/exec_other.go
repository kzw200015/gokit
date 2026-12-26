//go:build !unix

package devcmd

import "context"

func execReplace(ctx context.Context, bin string, args []string) error {
	return runCmd(ctx, nil, bin, args...)
}

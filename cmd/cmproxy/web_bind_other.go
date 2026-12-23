//go:build !darwin

package main

import (
	"context"
	"fmt"
	"net"
	"os"
)

func bindPlatformWebPorts(ctx context.Context) ([]webListener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return reserveWebPorts(net.Listen)
}

func webBindCLI([]string) int {
	fmt.Fprintln(os.Stderr, "privileged web bind helper is only available on macOS")
	return 1
}

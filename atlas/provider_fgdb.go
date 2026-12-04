//go:build !noFgdbProvider
// +build !noFgdbProvider

package atlas

// The point of this file is to load and register the file geodatabase provider.
// the file geodatabase provider can be excluded during the build with the `noFgdbProvider` build flag
// for example from the cmd/tegola directory:
//
// go build -tags 'noFgdbProvider'
import (
	_ "github.com/go-spatial/tegola/provider/fgdb"
)

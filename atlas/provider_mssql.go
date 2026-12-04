//go:build !noMssqlProvider
// +build !noMssqlProvider

package atlas

// The point of this file is to load and register the SQL Server provider.
// the SQL Server provider can be excluded during the build with the `noMssqlProvider` build flag
// for example from the cmd/tegola directory:
//
// go build -tags 'noMssqlProvider'
import (
	_ "github.com/go-spatial/tegola/provider/mssql"
)

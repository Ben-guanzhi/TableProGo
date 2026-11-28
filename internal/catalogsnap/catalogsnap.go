// Package catalogsnap caches one connection's whole object list for quick-open.
//
// L2 host-sdk owns the cache policy now; this package is a thin adapter that
// keeps the product's import path and API unchanged. Reading the catalog stays
// behind Source, which the product implements with its own driver and pool.
package catalogsnap

import sdk "github.com/Ben-guanzhi/host-sdk/catalogsnap"

type Match = sdk.Match
type Limits = sdk.Limits
type Source = sdk.Source
type Cache = sdk.Cache

var ErrUnusable = sdk.ErrUnusable

func SortMatches(rows []Match) { sdk.SortMatches(rows) }

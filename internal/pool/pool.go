// Package pool keeps one database/sql pool per database.
//
// L2 host-sdk owns the cache policy now (LRU, global admission, dial gate,
// drain); this package is a thin adapter that keeps the product's import path
// and API unchanged. How a pool is actually opened stays with the caller,
// which knows the engine, the DSN and whether a tunnel is in effect.
package pool

import (
	"context"
	"database/sql"
	"time"

	sdk "github.com/Ben-guanzhi/host-sdk/pool"
)

const (
	// DefaultMax is how many per-database pools one connection keeps live.
	DefaultMax = sdk.DefaultMax
	// CloseGrace bounds how long an evicted pool waits for its in-flight
	// statements before it is closed anyway.
	CloseGrace = sdk.CloseGrace
)

// GlobalMaxPools and GlobalGateTimeout are the admission knobs. They are kept
// as variables for source compatibility; SetGlobalLimits forwards them to the
// SDK, which owns the actual gate. Tests must go through SetGlobalLimits
// instead of assigning these directly (a copy would not reach the SDK).
var (
	GlobalMaxPools    = sdk.GlobalMaxPools
	GlobalGateTimeout = sdk.GlobalGateTimeout
)

// SetGlobalLimits forwards the admission knobs to the SDK gate.
func SetGlobalLimits(maxPools int, gateTimeout time.Duration) {
	GlobalMaxPools, GlobalGateTimeout = maxPools, gateTimeout
	sdk.SetGlobalLimits(maxPools, gateTimeout)
}

// Opener opens a pool for one database. It is called with the database name the
// caller asked for and must return a connected pool.
type Opener = sdk.Opener

// Set is the cache for one connection. The zero value is not usable; call New.
type Set = sdk.Set

// New returns a cache that opens pools through open and keeps at most max of
// them (0 means DefaultMax). The drain/closing policy is the SDK's (no Sink:
// fence and drain, bounded by CloseGrace).
func New(open Opener, max int) *Set {
	return sdk.New(open, max, nil)
}

// Get returns the pool for database, opening it on first use.
func Get(s *Set, database string) (*sql.DB, error) { return s.Get(database) }

// GetContext is the cancellation-aware form of Get.
func GetContext(s *Set, ctx context.Context, database string) (*sql.DB, error) {
	return s.GetContext(ctx, database)
}

// Len reports how many pools are cached (tests and diagnostics).
func Len(s *Set) int { return s.Len() }

// Order returns the cache keys from least- to most-recently-used.
func Order(s *Set) []string { return s.Order() }

// Close closes every cached pool and invalidates any dial in flight.
func Close(s *Set) { s.Close() }

// GlobalCount reports the number of open pools (tests and diagnostics).
func GlobalCount() int { return sdk.GlobalCount() }

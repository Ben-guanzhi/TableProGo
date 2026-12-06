package main

// Route for the server metrics board (P3). It reaches the extension through
// App.feature and a port interface; a disabled extension answers "内置扩展已禁用".

const entryServerMetrics = "server-metrics"

// ServerMetrics returns the board of one open connection. The connection is
// resolved first so a closed one is reported as such, not as an empty board.
func (a *App) ServerMetrics(connID string) ([]ServerMetric, error) {
	impl, release, err := a.feature(entryServerMetrics)
	if err != nil {
		return nil, err
	}
	defer release()
	if _, err := a.liveConnection(connID); err != nil {
		return nil, err
	}
	return impl.(serverMetricsPort).Collect(a.opContext(), connID)
}

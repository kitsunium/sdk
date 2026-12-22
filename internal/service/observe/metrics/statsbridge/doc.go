// Package statsbridge exposes engine statistics through metrics observers
// (#871). RegisterObservers reads each source once per collection. Cache
// and Docstore accept bound Stats methods, Queue accepts a broker counter
// and Forward reads a callback that projects a forwarder's state onto
// ForwardStatsValue. Engines stay independent of the metrics package.
// Every name is kitsunium.<engine>.<statistic>.
package statsbridge

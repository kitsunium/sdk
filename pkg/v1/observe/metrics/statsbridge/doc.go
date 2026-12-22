// Package statsbridge supplies observers for metrics.RegisterObservers (#871).
// Pass a bound Stats method to Cache or Docstore, a broker counter to Queue
// and a callback returning ForwardStats to Forward. The callback projects
// the forwarder's gauges and counters from one snapshot per collection.
// Each metric uses kitsunium.<engine>.<statistic> and carries InstanceKey
// when the caller provides an instance name.
package statsbridge

# statsbridge

Package `statsbridge` turns the Stats value of each SDK engine that has one
into a metrics `Observer` (#871), for `metrics.RegisterObservers`, which reads
it once per collection: the kernel cache (and the data/cache engines on it),
the docstore, the store-and-forward queue and the queue brokers' `Counter`.
Cache and Docstore use bound methods. Forward takes a callback returning
`ForwardStatsValue`, so the observer can work with any forwarder. The engines
stay independent of the metrics domain. See `CLAUDE.md`.

// Package app — who may call an operation: the principal, the rules and their
// checks.
//
// Package app — activities: what a daemon's idle stop waits for besides its
// connections, a notion of the product's own — sessions still open, work
// still queued.
//
// Package app — the App: the services a product mounts, served by one process.
//
// Package app — the static analysis a product can be given: the platform's
// analyzer, run in the background in dev (ADR 0147 §1).
//
// Package app — process profiles: what an app does with its process (ADR
// 0147 §5) — serve, run as a daemon, or run one CLI command — and the
// singleton lock.
//
// Package app — authentication: the handler that says who calls, and the user
// it names.
//
// Package app — the catalog of the generic mechanics a node is built from.
//
// Package app — CLI commands: a short command of the product that Main runs
// once, in the CLI profile, and whose status is the process's.
//
// Package app — commands: an operation that changes something, with one
// handler.
//
// Package app — the app's options and environments.
//
// Package app — databases: the SQL engines a store can be kept on.
//
// Package app — the interfaces of databases: the engine a connector gives, and
// what the framework asks of it.
//
// Package app — the decoding of a request into its typed value.
//
// Package app is a framework in which every product is its own diagram.
//
// A product is made of services. A service declares its building blocks as
// package-level values, through its methods:
//
//	var Service = app.NewService("todos", "The todo list.")
//
//	var Todos = Service.Store("todos", func(t Todo) string { return t.ID })
//
//	var Changes = Service.Topic[ChangeEvent]("changes")
//
//	var Lifecycle = Service.Workflow("lifecycle", Todos, func(t *Todo) *Status { return &t.Status }).
//		Initial(Open).
//		On("complete", Open, Done).
//		After("auto-archive", 2*time.Minute, Done, Archived).
//		OnTransition(announce)
//
//	var Complete = Service.Command("complete", complete).
//		Expose("POST /todos/{id}/complete", app.Anyone())
//
//	func complete(ctx context.Context, in ByID) (Todo, error) {
//		return Lifecycle.Fire(ctx, in.ID, "complete")
//	}
//
// An [App] mounts services and runs them as one process:
//
//	var App = app.NewApp("todo", todos.Service, activity.Service)
//
//	func main() { os.Exit(App.Main(context.Background(), os.Args[1:])) }
//
// # The diagram
//
// The values a product declares are also its description. [App].Graph
// returns the product as a [model.Graph]: every node with the position of its
// declaration and of the function it runs, the edges that exist by
// construction, the edges the running product observed — each with its
// counters — and, in dev, the edges the static analysis found in the code,
// each with its call sites. In dev the app serves it, live, in the Studio at
// /_app/.
//
// # Building blocks
//
//   - [Service].Command and [Service].Query: the product's operations — a
//     command changes something and runs in one transaction, a query reads.
//     Each is internal until it is exposed: the code that needs it runs it
//     with [Command].Dispatch or [Query].Ask, which is how one service
//     reaches another. [Command].Expose and [Query].Expose give it a route,
//     which says who may run it: the operation's permission
//     ([Command].Allow) or rule ([Command].Authorize), or a marker that it is
//     open on purpose — [Anyone], [AnyUser]. The start refuses an exposure
//     that says none.
//   - [Service].Endpoint: a typed HTTP endpoint, for what HTTP itself is
//     about — a webhook a third party calls. A request passes the endpoint's
//     limits ([RateLimit], [RateLimitPerClient], [Bulkhead]) and the check of
//     its headers ([CheckHeaders]), then is decoded strictly — path, query and
//     header fields by tag, the rest from a JSON body —, validated from its
//     `validate` tags, and handled within the endpoint's [Timeout].
//     [Endpoint].Call runs it in-process; a port calls its implementation
//     ([Service].Implement) so.
//   - [Service].Store: a typed, keyed collection, persisted atomically when
//     the app has a data directory, or in a table of the database that
//     keeps it.
//   - [Transact]: one transaction — what it writes commits together, what
//     it publishes, mails or dispatches leaves at the commit.
//   - [Service].Topic and [Service].Subscribe: asynchronous messages,
//     delivered at least once to every subscription, retried, dead-lettered.
//   - [Service].Workflow: a state machine over a store — event transitions
//     fired by code, timer and guard transitions fired by the daemon's own
//     loop, hooks on entry and after every transition.
//   - [Service].Every and [Service].Cron: scheduled jobs.
//   - [Service].Static: a frontend.
//   - [Service].Listen: an inbound port that is not HTTP — a private socket on
//     this machine speaking a versioned contract (pkg/v1/proc/ipc).
//   - [Service].CLI: a short command-line command, run once by [App].Main.
//
// The app, the composition root, says where the data lives: [Database]
// declares a database on an engine module the product's main imports —
// github.com/kitsunium/sdk/framework/connectors/postgres and its siblings,
// the only code that imports a driver — and [Keeps] which stores it keeps. A
// service never names a database: its handle is its store, which runs on
// the SDK's document store over SQL there, a table per store.
//
// Declaring never fails: a mistake is recorded with its position and
// [App].Start reports every one at once ([DiagnosticsError]).
//
// # Modules
//
// A module ([NewModule]) is a Go module's services, which a product mounts as
// one — [App].With at its defaults, [Mount] with a [Prefix] or a [Bind]. What
// it declares is qualified with its name: its services are
// "<module>.<service>", its settings and secrets "<module>.<name>", its
// routes served under its prefix; a module it [Requires] is mounted with it,
// and the modules start first. A mount given [Only] holds in the
// environments it names alone — app.Mount(m, app.Only("dev", "staging")).
//
// # Processes
//
// An app has a process profile ([Profile]): a server (the default) serves
// HTTP; a daemon serves no HTTP, answers on its listeners and may stop when
// idle ([IdleStop]) — no connection open and no [Service].Activity busy —; a
// CLI run opens what one command reads, runs it and exits. A command may be
// the app's default ([DefaultCommand]: every argument that names no other
// command is its) and never fail its shell ([FailSafe]). [Singleton] keeps
// one process of an app per machine, [SingletonPer] one per user, executable
// or configuration ([PerUID], [PerExecutable], [PerConfigDir], [PerEnv]), and
// [SocketPer] names a listener's socket the same way ([SocketPathFor] computes it
// for a client). [Stop] ends the run of the app a context runs in. A binary
// ([NewBinary]) holds process roles — an app each, selected by the leading
// arguments — which talk only through a declared contract ([Binary].Talks).
//
// # Running
//
// [App].Main understands its commands — serve, graph, healthcheck, config,
// secrets, migrate — and the environment: <PRODUCT>_ENV (dev serves the Studio; production is the default),
// <PRODUCT>_ADDR or PORT, <PRODUCT>_DATA_DIR, <PRODUCT>_ALLOWED_HOSTS, <PRODUCT>_LOG_LEVEL. The
// Studio's pages are the kit tool's, not the product's: in dev a server
// serves the read-only API the Studio reads, and no route that acts on the
// product exists. The mechanics underneath — lifecycle, health, scheduler, queue, tracing,
// logging, validation, resilience, identifiers — are the kitsunium SDK's.
//
// Package app — endpoints: an HTTP route and the operation it serves.
//
// Package app — the errors a product returns to its callers, and their wire
// mapping.
//
// Package app — exposures: an operation an endpoint serves over HTTP, and
// who may run it.
//
// Package app — reading a record's former values.
//
// Package app — legal holds: records kept whatever their retention says.
//
// Package app — secondary indexes of a store.
//
// Package app — jobs: scheduled work run by the daemon's loop.
//
// Package app — listeners: inbound ports that are not HTTP, a private socket
// speaking a versioned contract (ADR 0148).
//
// Package app — loops: work the daemon waits for, woken by time or by events.
//
// Package app — mailers: a durable outbox and the transport that empties it.
//
// Package app — modules: a set of services a product mounts as one.
//
// Package app — the mount of a module: its prefix and its bindings.
//
// Package app — operations: a typed request answered by a typed response.
//
// Package app — the password policy of a store's fields.
//
// Package app — ports: an operation a service needs and does not implement.
//
// Package app — privacy: the framework's own service for holds and the journal.
//
// Package app — erasure: a record's personal data removed as its retention
// would.
//
// Package app — export: a person's data as the framework gives it back.
//
// Package app — CPU profiles of the running process, for the Studio.
//
// Package app — queries: an operation that reads and changes nothing.
//
// Package app — rate limits on an endpoint, per client.
//
// Package app — records: the product's data as modules and the Studio reach
// it.
//
// Package app — replacements: a test's substitute for an operation.
//
// Package app — the HTTP request and response an endpoint can reach.
//
// Package app — retention: how long a store keeps its personal data.
//
// Package app — revisions: a record keeps its versions, diffed and
// restored.
//
// Package app — binaries and their process roles: one executable, several
// Apps, and the versioned contracts between them (D22).
//
// Package app — scopes: the parts of a singleton's lock or of a socket's
// path that are only known at the start — the user, the executable, a
// configuration directory —, so one declaration keeps one process per user,
// per installed copy or per configuration.
//
// Package app — secrets: the values the product declares and the operator
// provides.
//
// Package app — where the secrets are kept, per environment.
//
// Package app — services: a bounded context and the building blocks it owns.
//
// Package app — settings: a value the environment gives a service.
//
// Package app — the interfaces of settings: the values a setting holds, and
// what the framework reads of a declaration.
//
// Package app — frontends: static assets the product serves.
//
// Package app — stores: a typed, keyed collection of entities.
//
// Package app — telemetry: the numbers a product reports, exported on a
// private socket when the deployment asks for them (ADR 0149).
//
// Package app — topics and subscriptions: asynchronous messages of one type.
//
// Package app — transactions: what a unit of work writes commits together,
// and what it sends leaves at its commit.
//
// Package app — watches: how a module hears the writes of a product's marked
// fields.
//
// Package app — workflows: a state machine over the entities of one store.
package app

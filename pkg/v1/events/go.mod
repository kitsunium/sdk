module github.com/kitsunium/sdk/pkg/v1/events

go 1.27.5

replace github.com/kitsunium/sdk/internal => ../../../internal

require (
	github.com/kitsunium/sdk/internal v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/errs v0.0.0-00010101000000-000000000000
)

replace github.com/kitsunium/sdk/pkg/v1/errs => ../errs

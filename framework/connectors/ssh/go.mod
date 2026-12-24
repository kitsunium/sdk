module github.com/kitsunium/sdk/framework/connectors/ssh

go 1.27.5

require (
	github.com/kitsunium/sdk v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/internal v0.0.0-00010101000000-000000000000
	golang.org/x/crypto v0.55.0
)

require (
	github.com/kitsunium/sdk/pkg/v1/crypto v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/data v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/lock v0.0.0-00010101000000-000000000000 // indirect
	golang.org/x/sys v0.47.0 // indirect
)

replace github.com/kitsunium/sdk => ../../..

replace github.com/kitsunium/sdk/internal => ../../../internal

replace github.com/kitsunium/sdk/pkg/v1/app => ../../../pkg/v1/app

replace github.com/kitsunium/sdk/pkg/v1/crypto => ../../../pkg/v1/crypto

replace github.com/kitsunium/sdk/pkg/v1/data => ../../../pkg/v1/data

replace github.com/kitsunium/sdk/pkg/v1/id => ../../../pkg/v1/id

replace github.com/kitsunium/sdk/pkg/v1/lock => ../../../pkg/v1/lock

replace github.com/kitsunium/sdk/pkg/v1/validation => ../../../pkg/v1/validation

replace github.com/kitsunium/sdk/pkg/v1/errs => ../../../pkg/v1/errs

replace github.com/kitsunium/sdk/pkg/v1/proc => ../../../pkg/v1/proc

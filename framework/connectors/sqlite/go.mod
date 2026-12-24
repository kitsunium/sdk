module github.com/kitsunium/sdk/framework/connectors/sqlite

go 1.27.5

require (
	github.com/kitsunium/sdk v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/app v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/clock v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/data v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/errs v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/proc v0.0.0-00010101000000-000000000000
	github.com/kitsunium/sdk/pkg/v1/security v0.0.0-00010101000000-000000000000
	modernc.org/sqlite v1.59.0
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/kitsunium/sdk/internal v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/concur v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/crypto v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/id v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/lock v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/net v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/observe v0.0.0-00010101000000-000000000000 // indirect
	github.com/kitsunium/sdk/pkg/v1/validation v0.0.0-00010101000000-000000000000 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/tools v0.49.0 // indirect
	modernc.org/libc v1.75.7 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace github.com/kitsunium/sdk => ../../..

replace github.com/kitsunium/sdk/internal => ../../../internal

replace github.com/kitsunium/sdk/pkg/v1/app => ../../../pkg/v1/app

replace github.com/kitsunium/sdk/pkg/v1/clock => ../../../pkg/v1/clock

replace github.com/kitsunium/sdk/pkg/v1/concur => ../../../pkg/v1/concur

replace github.com/kitsunium/sdk/pkg/v1/crypto => ../../../pkg/v1/crypto

replace github.com/kitsunium/sdk/pkg/v1/data => ../../../pkg/v1/data

replace github.com/kitsunium/sdk/pkg/v1/errs => ../../../pkg/v1/errs

replace github.com/kitsunium/sdk/pkg/v1/net => ../../../pkg/v1/net

replace github.com/kitsunium/sdk/pkg/v1/observe => ../../../pkg/v1/observe

replace github.com/kitsunium/sdk/pkg/v1/proc => ../../../pkg/v1/proc

replace github.com/kitsunium/sdk/pkg/v1/security => ../../../pkg/v1/security

replace github.com/kitsunium/sdk/pkg/v1/id => ../../../pkg/v1/id

replace github.com/kitsunium/sdk/pkg/v1/lock => ../../../pkg/v1/lock

replace github.com/kitsunium/sdk/pkg/v1/validation => ../../../pkg/v1/validation

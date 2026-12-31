module loadedmile/approvals

go 1.26.0

require (
	github.com/jackc/pgx/v5 v5.14.1
	loadedmile/coverage v0.0.0
	loadedmile/dispatch v0.0.0
	loadedmile/ops v0.0.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
)

// Only the tests use other parts: the real dispatch and the real coverage.
replace (
	loadedmile/coverage => ../coverage
	loadedmile/dispatch => ../dispatch
	loadedmile/ops => ../ops
)

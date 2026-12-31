module loadedmile/events

go 1.26.0

replace (
	loadedmile/dispatch => ../dispatch
	loadedmile/packets => ../packets
)

require (
	github.com/jackc/pgx/v5 v5.14.1
	loadedmile/dispatch v0.0.0-00010101000000-000000000000
	loadedmile/packets v0.0.0-00010101000000-000000000000
)

require (
	codeberg.org/go-pdf/fpdf v0.12.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

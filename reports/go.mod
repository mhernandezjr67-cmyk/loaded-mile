module loadedmile/reports

go 1.26.0

require (
	codeberg.org/go-pdf/fpdf v0.12.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

require (
	github.com/jackc/pgx/v5 v5.14.1
	loadedmile/packets v0.0.0
)

replace (
	loadedmile/charting => ../charting
	loadedmile/packets => ../packets
)

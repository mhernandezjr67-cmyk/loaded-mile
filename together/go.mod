module loadedmile/together

go 1.26.0

require (
	github.com/jackc/pgx/v5 v5.14.1
	loadedmile/app v0.0.0
	loadedmile/claims v0.0.0
	loadedmile/collections v0.0.0-00010101000000-000000000000
	loadedmile/coverage v0.0.0
	loadedmile/demo v0.0.0-00010101000000-000000000000
	loadedmile/gateway v0.0.0
	loadedmile/ops v0.0.0-00010101000000-000000000000
	loadedmile/series v0.0.0-00010101000000-000000000000
)

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hhrutter/tiff v1.0.7 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/ledongthuc/pdf v0.0.0-20261209143936-5d80f2d4399e // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-runewidth v0.0.31 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/pdfcpu/pdfcpu v0.16.4 // indirect
	github.com/pkg/sftp v1.13.13 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/xdg-go/stringprep v1.0.4 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/image v0.47.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	loadedmile/charting v0.0.0-00010101000000-000000000000 // indirect
	loadedmile/compliance v0.0.0-00010101000000-000000000000 // indirect
	loadedmile/core v0.0.0 // indirect
	loadedmile/core/bridge v0.0.0-00010101000000-000000000000 // indirect
	loadedmile/dispatch v0.0.0-00010101000000-000000000000 // indirect
	loadedmile/patients v0.0.0 // indirect
	loadedmile/patients/bridge v0.0.0-00010101000000-000000000000 // indirect
	loadedmile/rulebook v0.0.0-00010101000000-000000000000 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.64.0 // indirect
)

// Every part is used as it stands in this repository.
replace (
	loadedmile/app => ../app
	loadedmile/charting => ../charting
	loadedmile/claims => ../claims
	loadedmile/collections => ../collections
	loadedmile/compliance => ../compliance
	loadedmile/core => ../core
	loadedmile/core/bridge => ../app/bridge/core
	loadedmile/coverage => ../coverage
	loadedmile/demo => ..
	loadedmile/dispatch => ../dispatch
	loadedmile/gateway => ../gateway
	loadedmile/learning => ../learning
	loadedmile/ops => ../ops
	loadedmile/patients => ../patients
	loadedmile/patients/bridge => ../app/bridge/patients
	loadedmile/rulebook => ../rulebook
	loadedmile/series => ../series
	loadedmile/workspace => ../workspace
)

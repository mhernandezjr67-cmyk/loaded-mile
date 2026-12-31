module loadedmile/world/feed

go 1.26.0

require (
	github.com/jackc/pgx/v5 v5.14.1
	loadedmile/charting v0.0.0-00010101000000-000000000000
	loadedmile/claims v0.0.0
	loadedmile/coding v0.0.0-00010101000000-000000000000
	loadedmile/compliance v0.0.0-00010101000000-000000000000
	loadedmile/coverage v0.0.0-00010101000000-000000000000
	loadedmile/demo v0.0.0
	loadedmile/dispatch v0.0.0-00010101000000-000000000000
	loadedmile/learning v0.0.0-00010101000000-000000000000
	loadedmile/rulebook v0.0.0-00010101000000-000000000000
	loadedmile/world v0.0.0
)

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/hhrutter/tiff v1.0.7 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/ledongthuc/pdf v0.0.0-20261209143936-5d80f2d4399e // indirect
	github.com/mattn/go-runewidth v0.0.31 // indirect
	github.com/pdfcpu/pdfcpu v0.16.4 // indirect
	github.com/pkg/sftp v1.13.13 // indirect
	github.com/xdg-go/stringprep v1.0.4 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/image v0.47.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace (
	loadedmile/charting => ../../charting
	loadedmile/claims => ../../claims
	loadedmile/coding => ../../coding
	loadedmile/compliance => ../../compliance
	loadedmile/coverage => ../../coverage
	loadedmile/demo => ../../
	loadedmile/dispatch => ../../dispatch
	loadedmile/learning => ../../learning
	loadedmile/rulebook => ../../rulebook
	loadedmile/world => ../
)

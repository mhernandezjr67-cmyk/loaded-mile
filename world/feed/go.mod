module loadedmile/world/feed

go 1.26.0

require (
	loadedmile/claims v0.0.0
	loadedmile/demo v0.0.0
	loadedmile/world v0.0.0
)

require (
	github.com/kr/fs v0.1.0 // indirect
	github.com/pkg/sftp v1.13.13 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

replace (
	loadedmile/charting => ../../charting
	loadedmile/claims => ../../claims
	loadedmile/demo => ../../
	loadedmile/learning => ../../learning
	loadedmile/rulebook => ../../rulebook
	loadedmile/world => ../
)

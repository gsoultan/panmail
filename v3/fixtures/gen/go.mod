// A module of its own, so that `go build ./...`, `go vet ./...` and
// govulncheck at the repository root never reach into v3/.
//
// The path sits under github.com/gsoultan/panmail so that it may import the
// gateway's internal packages: the fixtures are written by v2's own code, not
// by a copy of it.
module github.com/gsoultan/panmail/cmd/v3fixtures

go 1.27.5

require (
	github.com/gsoultan/panmail v0.0.0
	github.com/jackc/pgx/v5 v5.10.0
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gsoultan/caduceus v0.3.0 // indirect
	github.com/gsoultan/storm/v2 v2.1.7 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	modernc.org/libc v1.73.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
	modernc.org/sqlite v1.53.0 // indirect
)

replace github.com/gsoultan/panmail => ../../..

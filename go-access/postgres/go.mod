module github.com/JaimeStill/spike-spicedb/go-access/postgres

go 1.27

require (
	github.com/JaimeStill/spike-spicedb/go-access v0.0.0
	github.com/standards-lab/go-database v0.14.0
	github.com/standards-lab/go-database/postgres v0.8.0
	github.com/standards-lab/sqlate v0.9.0
	github.com/standards-lab/sqlate/postgres v0.10.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/standards-lab/go-core v0.15.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
)

replace github.com/JaimeStill/spike-spicedb/go-access => ../

module github.com/JaimeStill/spike-spicedb

go 1.27

require (
	github.com/JaimeStill/spike-spicedb/go-access v0.0.0
	github.com/JaimeStill/spike-spicedb/go-access/postgres v0.0.0
	github.com/JaimeStill/spike-spicedb/go-access/spicedb v0.0.0
	github.com/authzed/authzed-go v1.11.0
	github.com/standards-lab/blobfs v0.9.0
	github.com/standards-lab/blobfs/postgres v0.7.0
	github.com/standards-lab/go-core v0.15.0
	github.com/standards-lab/go-database v0.14.0
	github.com/standards-lab/go-database/postgres v0.8.0
	github.com/standards-lab/go-messaging v0.11.0
	github.com/standards-lab/go-messaging/postgres v0.8.0
	github.com/standards-lab/go-web-sdk v0.22.0
	github.com/standards-lab/sqlate v0.9.0
	github.com/standards-lab/sqlate/postgres v0.10.0
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261214173527-5f09e1c32006
	google.golang.org/grpc v1.86.0
)

require (
	buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go v1.36.11-20260415201107-50325440f8f2.1 // indirect
	github.com/cenkalti/backoff/v4 v4.3.0 // indirect
	github.com/envoyproxy/protoc-gen-validate v1.3.3 // indirect
	github.com/grpc-ecosystem/grpc-gateway/v2 v2.29.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/jzelinskie/stringz v0.0.3 // indirect
	github.com/planetscale/vtprotobuf v0.6.1-0.20240319094008-0393e58bdf10 // indirect
	golang.org/x/net v0.60.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20260921155816-b14227669459 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/JaimeStill/spike-spicedb/go-access => ./go-access

replace github.com/JaimeStill/spike-spicedb/go-access/postgres => ./go-access/postgres

replace github.com/JaimeStill/spike-spicedb/go-access/spicedb => ./go-access/spicedb

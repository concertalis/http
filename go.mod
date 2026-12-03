module github.com/concertalis/http

go 1.27

require (
	github.com/concertalis/contracts v0.1.0
	github.com/concertalis/validator v0.1.0
)

// Pre-publication stand-ins: neither module is published yet, so the checkouts
// beside this repository supply them. Remove these replaces before the first
// tag, as the compatibility manifest records the published versions.
replace (
	github.com/concertalis/contracts => ../contracts
	github.com/concertalis/validator => ../validator
)
